package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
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
		syncOnly     = flag.Bool("sync-only", false, "sync the RSS feed into state without sending any notifications and exit")
		testDiscord  = flag.Bool("test-discord", false, "send a test embed to the configured Discord channel and exit")
		testWrike    = flag.Bool("test-wrike", false, "create a test Wrike task using the latest matching macOS release (without sending Discord) and exit")
		wrikeFolders = flag.Bool("wrike-folders", false, "list accessible Wrike folders and IDs and exit")
		wrikeTaskID  = flag.String("wrike-task", "", "inspect a Wrike task by numeric web ID or v4 ID and exit")
		notifyLatest = flag.Bool("notify-latest", false, "fetch and deliver the latest matching release to all enabled targets and exit")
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Discovery helpers work even when wrike.enabled is false (just need wrike.token or WRIKE_TOKEN).
	if *wrikeFolders {
		tok, err := cfg.ResolveWrikeToken(ctx)
		if err != nil {
			logger.Error("failed to resolve Wrike token", "error", err)
			os.Exit(1)
		}
		wCfg := cfg.Wrike
		wCfg.Token = tok
		wc := notifier.NewWrikeClient(httpClient, wCfg)
		folders, err := wc.ListFolders(ctx)
		if err != nil {
			logger.Error("failed to list Wrike folders", "error", err)
			os.Exit(1)
		}
		for _, f := range folders {
			kind := "Folder"
			if f.Project != nil {
				kind = "Project"
			}
			fmt.Printf("%-20s  %-8s  %-14s  %s\n", f.ID, kind, f.Scope, f.Title)
		}
		return
	}

	if *wrikeTaskID != "" {
		tok, err := cfg.ResolveWrikeToken(ctx)
		if err != nil {
			logger.Error("failed to resolve Wrike token", "error", err)
			os.Exit(1)
		}
		wCfg := cfg.Wrike
		wCfg.Token = tok
		wc := notifier.NewWrikeClient(httpClient, wCfg)
		task, err := wc.InspectTask(ctx, *wrikeTaskID)
		if err != nil {
			logger.Error("failed to inspect Wrike task", "id", *wrikeTaskID, "error", err)
			os.Exit(1)
		}
		out, _ := json.MarshalIndent(task, "", "  ")
		fmt.Println(string(out))
		return
	}

	if err := cfg.ResolveSecrets(ctx); err != nil {
		logger.Error("failed to resolve secrets", "error", err)
		os.Exit(1)
	}

	var (
		discordClient *notifier.DiscordClient
		wrikeClient   *notifier.WrikeClient
		targets       []notifier.Target
	)

	// Place Wrike before Discord so Discord embeds automatically include the created Wrike task link.
	if cfg.Wrike.Enabled {
		wrikeClient = notifier.NewWrikeClient(httpClient, cfg.Wrike)
		targets = append(targets, wrikeClient)
	}
	if cfg.Discord.Enabled {
		discordClient = notifier.NewDiscordClient(
			httpClient,
			cfg.Discord.APIBase,
			cfg.Discord.BotToken,
			cfg.Discord.ChannelID,
			cfg.Discord.Mention,
		)
		targets = append(targets, discordClient)
	}

	if *testDiscord {
		if discordClient == nil {
			logger.Error("cannot run -test-discord while discord.enabled is false")
			os.Exit(1)
		}
		if err := discordClient.SendTestMessage(ctx); err != nil {
			logger.Error("failed to send Discord test message", "error", err)
			os.Exit(1)
		}
		logger.Info("Discord test message sent successfully", "channel_id", cfg.Discord.ChannelID)
		return
	}

	feedClient := feed.NewClient(httpClient)

	if *testWrike {
		if wrikeClient == nil {
			logger.Error("cannot run -test-wrike while wrike.enabled is false")
			os.Exit(1)
		}
		st, err := store.Open(cfg.StateFile)
		if err != nil {
			logger.Error("failed to open state store", "path", cfg.StateFile, "error", err)
			os.Exit(1)
		}
		mon := monitor.New(cfg, feedClient, st, nil, logger)
		rel, err := mon.LatestMatchingRelease(ctx)
		if err != nil {
			logger.Error("failed to fetch latest matching release for Wrike test", "error", err)
			os.Exit(1)
		}
		task, err := wrikeClient.CreateReleaseTask(ctx, *rel)
		if err != nil {
			logger.Error("failed to create Wrike test task", "error", err)
			os.Exit(1)
		}
		logger.Info("Wrike test task created successfully",
			"task_id", task.ID,
			"title", task.Title,
			"permalink", task.Permalink,
		)
		return
	}

	if len(targets) == 0 {
		logger.Warn("all notification targets (discord, wrike) are disabled")
	}

	st, err := store.Open(cfg.StateFile)
	if err != nil {
		logger.Error("failed to open state store", "path", cfg.StateFile, "error", err)
		os.Exit(1)
	}

	mon := monitor.New(cfg, feedClient, st, targets, logger)

	if *notifyLatest {
		rel, err := mon.NotifyLatest(ctx)
		if err != nil {
			logger.Error("failed to notify latest release", "error", err)
			os.Exit(1)
		}
		logger.Info("sent latest release notification",
			"title", rel.Title,
			"link", rel.Link,
			"wrike_url", rel.WrikeTaskURL,
		)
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

	if *syncOnly {
		report, err := mon.CheckWithOptions(ctx, monitor.CheckOptions{SyncOnly: true})
		if err != nil {
			logger.Error("sync-only check failed", "error", err)
			os.Exit(1)
		}
		logger.Info("sync-only completed",
			"total_items", report.TotalItems,
			"silent_updated", report.SilentUpdated,
			"duplicates", report.Duplicates,
			"pruned_expired", report.PrunedExpired,
		)
		return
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
		"wrike_enabled", cfg.Wrike.Enabled,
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
