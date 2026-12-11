package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFromFileAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	raw := `{
		"products": ["macOS"],
		"include_beta": false,
		"poll_interval": "5m",
		"state_file": "data/custom.json",
		"discord": {
			"enabled": true,
			"bot_token": "file-token",
			"channel_id": "1234567890"
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("DISCORD_BOT_TOKEN", "env-token")
	t.Setenv("APPLE_PRODUCTS", "macOS, iOS")
	t.Setenv("APPLE_INCLUDE_BETA", "true")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Discord.BotToken != "env-token" {
		t.Fatalf("expected env-token override, got %q", cfg.Discord.BotToken)
	}
	if cfg.Discord.ChannelID != "1234567890" {
		t.Fatalf("expected channel_id from file, got %q", cfg.Discord.ChannelID)
	}
	if !cfg.IncludeBeta {
		t.Fatalf("expected APPLE_INCLUDE_BETA override to true")
	}
	if len(cfg.Products) != 2 || cfg.Products[0] != "macOS" || cfg.Products[1] != "iOS" {
		t.Fatalf("unexpected products: %v", cfg.Products)
	}
	if cfg.PollDuration() != 5*time.Minute {
		t.Fatalf("expected 5m poll duration, got %s", cfg.PollDuration())
	}
}

func TestValidateRequiresDiscordCredsWhenEnabled(t *testing.T) {
	cfg := Default()
	cfg.Discord.Enabled = true
	cfg.Discord.BotToken = ""
	cfg.Discord.ChannelID = ""

	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error when discord bot_token is missing")
	}

	cfg.Discord.Enabled = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid config when discord disabled, got %v", err)
	}
}
