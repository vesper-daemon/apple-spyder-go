package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultFeedURL        = "https://developer.apple.com/news/releases/rss/releases.rss"
	DefaultPollInterval   = 10 * time.Minute
	DefaultStateFile      = "data/state.json"
	DefaultHTTPAddr       = ":8888"
	DefaultDiscordAPIBase = "https://discord.com/api/v10"
	DefaultDiscordMention = "@here A new macOS update is available — please update your Mac!"
	DefaultRequestTimeout = 15 * time.Second
)

// Config holds all runtime settings for apple-spyder-go.
type Config struct {
	FeedURL         string   `json:"feed_url"`
	Products        []string `json:"products"`
	IncludeBeta     bool     `json:"include_beta"`
	PollInterval    string   `json:"poll_interval"`
	StateFile       string   `json:"state_file"`
	SeedOnFirstRun  bool     `json:"seed_on_first_run"`
	HTTPAddr        string   `json:"http_addr"`
	RequestTimeout  string   `json:"request_timeout"`
	Discord         Discord  `json:"discord"`

	pollDuration    time.Duration
	timeoutDuration time.Duration
}

// Discord holds Discord Bot notification settings.
type Discord struct {
	Enabled   bool   `json:"enabled"`
	BotToken  string `json:"bot_token"`
	ChannelID string `json:"channel_id"`
	Mention   string `json:"mention"`
	APIBase   string `json:"api_base,omitempty"`
}

// Default returns a Config initialized with sensible defaults focused on stable macOS releases.
func Default() *Config {
	return &Config{
		FeedURL:        DefaultFeedURL,
		Products:       []string{"macOS"},
		IncludeBeta:    false,
		PollInterval:   DefaultPollInterval.String(),
		StateFile:      DefaultStateFile,
		SeedOnFirstRun: true,
		HTTPAddr:       DefaultHTTPAddr,
		RequestTimeout: DefaultRequestTimeout.String(),
		Discord: Discord{
			Enabled: true,
			Mention: DefaultDiscordMention,
			APIBase: DefaultDiscordAPIBase,
		},
	}
}

// Load reads configuration from a JSON file (if path is non-empty and exists)
// and applies environment variable overrides.
func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read config %q: %w", path, err)
			}
		} else {
			if err := json.Unmarshal(data, cfg); err != nil {
				return nil, fmt.Errorf("parse config %q: %w", path, err)
			}
		}
	}

	applyEnv(cfg)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("APPLE_FEED_URL")); v != "" {
		cfg.FeedURL = v
	}
	if v := strings.TrimSpace(os.Getenv("APPLE_PRODUCTS")); v != "" {
		parts := strings.Split(v, ",")
		products := make([]string, 0, len(parts))
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				products = append(products, s)
			}
		}
		if len(products) > 0 {
			cfg.Products = products
		}
	}
	if v, ok := parseEnvBool("APPLE_INCLUDE_BETA"); ok {
		cfg.IncludeBeta = v
	}
	if v := strings.TrimSpace(os.Getenv("POLL_INTERVAL")); v != "" {
		cfg.PollInterval = v
	}
	if v := strings.TrimSpace(os.Getenv("STATE_FILE")); v != "" {
		cfg.StateFile = v
	}
	if v, ok := parseEnvBool("SEED_ON_FIRST_RUN"); ok {
		cfg.SeedOnFirstRun = v
	}
	if v, ok := os.LookupEnv("HTTP_ADDR"); ok {
		cfg.HTTPAddr = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("REQUEST_TIMEOUT")); v != "" {
		cfg.RequestTimeout = v
	}
	if v, ok := parseEnvBool("DISCORD_ENABLED"); ok {
		cfg.Discord.Enabled = v
	}
	if v := strings.TrimSpace(os.Getenv("DISCORD_BOT_TOKEN")); v != "" {
		cfg.Discord.BotToken = v
	}
	if v := strings.TrimSpace(os.Getenv("DISCORD_CHANNEL_ID")); v != "" {
		cfg.Discord.ChannelID = v
	}
	if v, ok := os.LookupEnv("DISCORD_MENTION"); ok {
		cfg.Discord.Mention = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("DISCORD_API_BASE")); v != "" {
		cfg.Discord.APIBase = v
	}
}

func parseEnvBool(key string) (bool, bool) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return false, false
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, false
	}
	return b, true
}

// Validate checks configuration values and parses duration strings.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.FeedURL) == "" {
		return errors.New("feed_url must not be empty")
	}
	if len(c.Products) == 0 {
		return errors.New("products must contain at least one product keyword (e.g. macOS)")
	}
	if strings.TrimSpace(c.StateFile) == "" {
		return errors.New("state_file must not be empty")
	}

	d, err := time.ParseDuration(c.PollInterval)
	if err != nil {
		return fmt.Errorf("invalid poll_interval %q: %w", c.PollInterval, err)
	}
	if d < 30*time.Second {
		return fmt.Errorf("poll_interval must be at least 30s, got %s", d)
	}
	c.pollDuration = d

	if c.RequestTimeout == "" {
		c.RequestTimeout = DefaultRequestTimeout.String()
	}
	td, err := time.ParseDuration(c.RequestTimeout)
	if err != nil {
		return fmt.Errorf("invalid request_timeout %q: %w", c.RequestTimeout, err)
	}
	if td <= 0 {
		return fmt.Errorf("request_timeout must be positive, got %s", td)
	}
	c.timeoutDuration = td

	if c.Discord.APIBase == "" {
		c.Discord.APIBase = DefaultDiscordAPIBase
	}
	c.Discord.APIBase = strings.TrimRight(c.Discord.APIBase, "/")

	if c.Discord.Enabled {
		if strings.TrimSpace(c.Discord.BotToken) == "" {
			return errors.New("discord.bot_token (or DISCORD_BOT_TOKEN) is required when discord.enabled is true")
		}
		if strings.TrimSpace(c.Discord.ChannelID) == "" {
			return errors.New("discord.channel_id (or DISCORD_CHANNEL_ID) is required when discord.enabled is true")
		}
	}

	return nil
}

// PollDuration returns the parsed polling interval.
func (c *Config) PollDuration() time.Duration {
	return c.pollDuration
}

// TimeoutDuration returns the parsed HTTP request timeout.
func (c *Config) TimeoutDuration() time.Duration {
	return c.timeoutDuration
}
