package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
	"github.com/vesper-daemon/apple-spyder-go/internal/monitor"
	"github.com/vesper-daemon/apple-spyder-go/internal/notifier"
	"github.com/vesper-daemon/apple-spyder-go/internal/server"
	"github.com/vesper-daemon/apple-spyder-go/internal/store"
)

func main() {
	var (
		configPath   = flag.String("config", "config.json", "path to JSON config file (optional when using env vars)")
		once         = flag.Bool("once", false, "run a single release check and exit")
		testDiscord  = flag.Bool("test-discord", false, "send a test embed to the configured Discord channel and exit")
		notifyLatest = flag.Bool("notify-latest", false, "fetch and send the latest matching release to Discord immediately and exit")
	)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	httpClient := &http.Client{
		Timeout: cfg.TimeoutDuration(),
	}

	var notif notifier.Notifier = notifier.NoopNotifier{}
	if cfg.Discord.Enabled {
		notif = notifier.NewDiscordClient(
			httpClient,
			cfg.Discord.APIBase,
			cfg.Discord.BotToken,
			cfg.Discord.ChannelID,
			cfg.Discord.Mention,
		)
	} else {
		logger.Warn("discord notifications are disabled")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *testDiscord {
		if !cfg.Discord.Enabled {
			logger.Error("cannot run -test-discord while discord.enabled is false")
			os.Exit(1)
		}
		if err := notif.SendTestMessage(ctx); err != nil {
			logger.Error("failed to send Discord test message", "error", err)
			os.Exit(1)
		}
		logger.Info("Discord test message sent successfully", "channel_id", cfg.Discord.ChannelID)
		return
	}

	st, err := store.Open(cfg.StateFile)
	if err != nil {
		logger.Error("failed to open state store", "path", cfg.StateFile, "error", err)
		os.Exit(1)
	}

	feedClient := feed.NewClient(httpClient)
	mon := monitor.New(cfg, feedClient, st, notif, logger)

	if *notifyLatest {
		rel, err := mon.NotifyLatest(ctx)
		if err != nil {
			logger.Error("failed to notify latest release", "error", err)
			os.Exit(1)
		}
		logger.Info("sent latest release notification", "title", rel.Title, "link", rel.Link)
		return
	}

	runCheck := func() bool {
		report, err := mon.CheckOnce(ctx)
		if err != nil {
			logger.Error("release check failed", "error", err)
			return false
		}
		if !report.Seeded {
			logger.Info("release check completed",
				"total_items", report.TotalItems,
				"matched_new", report.MatchedItems,
				"notified", len(report.NotifiedItems),
			)
		}
		return true
	}

	if *once {
		if !runCheck() {
			os.Exit(1)
		}
		return
	}

	logger.Info("starting apple-spyder-go",
		"products", cfg.Products,
		"include_beta", cfg.IncludeBeta,
		"poll_interval", cfg.PollDuration().String(),
		"state_file", cfg.StateFile,
		"discord_enabled", cfg.Discord.Enabled,
	)

	var srv *server.Server
	if cfg.HTTPAddr != "" {
		srv = server.New(cfg.HTTPAddr, mon, logger)
		go func() {
			if err := srv.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("HTTP server stopped unexpectedly", "error", err)
			}
		}()
	}

	// Run initial check right away on startup.
	runCheck()

	ticker := time.NewTicker(cfg.PollDuration())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Info("shutting down apple-spyder-go")
			if srv != nil {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = srv.Shutdown(shutdownCtx)
				cancel()
			}
			return
		case <-ticker.C:
			runCheck()
		}
	}
}
