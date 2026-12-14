package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/secret"
)

const (
	DefaultFeedURL              = "https://developer.apple.com/news/releases/rss/releases.rss"
	DefaultPollInterval         = 10 * time.Minute
	DefaultStateFile            = "data/state.json"
	DefaultCutoffDays           = 3
	DefaultStateTTLDays         = 365
	DefaultHTTPAddr             = ":8888"
	DefaultDiscordAPIBase       = "https://discord.com/api/v10"
	DefaultDiscordMention       = "@here A new macOS update is available — please update your MacBook and confirm in Wrike!"
	DefaultWrikeAPIBase         = "https://www.wrike.com/api/v4"
	DefaultWrikeTitleTemplate   = "[Cybersecurity] Employee MacBook macOS Update Confirmation — {{MonthYear}}"
	DefaultWrikeImportance      = "Normal"
	DefaultWrikeStatus          = "Active"
	DefaultWrikeDueBusinessDays = 3
	DefaultRequestTimeout       = 15 * time.Second
)

// Config holds all runtime settings for apple-spyder-go.
type Config struct {
	FeedURL        string   `json:"feed_url"`
	Products       []string `json:"products"`
	IncludeBeta    bool     `json:"include_beta"`
	PollInterval   string   `json:"poll_interval"`
	StateFile      string   `json:"state_file"`
	SeedOnFirstRun bool     `json:"seed_on_first_run"`
	CutoffDays     int      `json:"cutoff_days"`
	StateTTLDays   int      `json:"state_ttl_days"`
	HTTPAddr       string   `json:"http_addr"`
	RequestTimeout string   `json:"request_timeout"`
	Discord        Discord  `json:"discord"`
	Wrike          Wrike    `json:"wrike"`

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

// Wrike holds Wrike API v4 task creation settings.
type Wrike struct {
	Enabled         bool            `json:"enabled"`
	Token           string          `json:"token"`
	APIBase         string          `json:"api_base,omitempty"`
	FolderID        string          `json:"folder_id"`
	TitleTemplate   string          `json:"title_template,omitempty"`
	Importance      string          `json:"importance,omitempty"`
	Status          string          `json:"status,omitempty"`
	CustomStatus    string          `json:"custom_status,omitempty"`
	DueBusinessDays int             `json:"due_business_days,omitempty"`
	Responsibles    []string        `json:"responsibles,omitempty"`
	Employees       []WrikeEmployee `json:"employees,omitempty"`
}

// WrikeEmployee represents one employee row in the macOS update confirmation table.
type WrikeEmployee struct {
	Name   string   `json:"name"`
	Models []string `json:"models"`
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
		CutoffDays:     DefaultCutoffDays,
		StateTTLDays:   DefaultStateTTLDays,
		HTTPAddr:       DefaultHTTPAddr,
		RequestTimeout: DefaultRequestTimeout.String(),
		Discord: Discord{
			Enabled: true,
			Mention: DefaultDiscordMention,
			APIBase: DefaultDiscordAPIBase,
		},
		Wrike: Wrike{
			Enabled:         false,
			APIBase:         DefaultWrikeAPIBase,
			TitleTemplate:   DefaultWrikeTitleTemplate,
			Importance:      DefaultWrikeImportance,
			Status:          DefaultWrikeStatus,
			DueBusinessDays: DefaultWrikeDueBusinessDays,
		},
	}
}

// Load reads configuration from a JSON file (if path is non-empty and exists)
// and applies environment variable overrides. Call ResolveSecrets before making API calls.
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

// ResolveSecrets resolves any keychain:... references for enabled integrations.
func (c *Config) ResolveSecrets(ctx context.Context) error {
	if c.Discord.Enabled {
		tok, err := secret.Resolve(ctx, c.Discord.BotToken)
		if err != nil {
			return fmt.Errorf("resolve discord.bot_token: %w", err)
		}
		c.Discord.BotToken = tok
	}
	if c.Wrike.Enabled {
		tok, err := secret.Resolve(ctx, c.Wrike.Token)
		if err != nil {
			return fmt.Errorf("resolve wrike.token: %w", err)
		}
		c.Wrike.Token = tok
	}
	return nil
}

// ResolveWrikeToken resolves wrike.token even when wrike.enabled is false (for CLI discovery flags).
func (c *Config) ResolveWrikeToken(ctx context.Context) (string, error) {
	if strings.TrimSpace(c.Wrike.Token) == "" {
		return "", errors.New("wrike.token (or WRIKE_TOKEN) is empty")
	}
	tok, err := secret.Resolve(ctx, c.Wrike.Token)
	if err != nil {
		return "", fmt.Errorf("resolve wrike.token: %w", err)
	}
	return tok, nil
}

func applyEnv(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("APPLE_FEED_URL")); v != "" {
		cfg.FeedURL = v
	}
	if v := strings.TrimSpace(os.Getenv("APPLE_PRODUCTS")); v != "" {
		if products := splitCSV(v); len(products) > 0 {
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
	if v := strings.TrimSpace(os.Getenv("CUTOFF_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.CutoffDays = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("STATE_TTL_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.StateTTLDays = n
		}
	}
	if v, ok := os.LookupEnv("HTTP_ADDR"); ok {
		cfg.HTTPAddr = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("REQUEST_TIMEOUT")); v != "" {
		cfg.RequestTimeout = v
	}

	// Discord overrides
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

	// Wrike overrides
	if v, ok := parseEnvBool("WRIKE_ENABLED"); ok {
		cfg.Wrike.Enabled = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_TOKEN")); v != "" {
		cfg.Wrike.Token = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_API_BASE")); v != "" {
		cfg.Wrike.APIBase = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_FOLDER_ID")); v != "" {
		cfg.Wrike.FolderID = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_TITLE_TEMPLATE")); v != "" {
		cfg.Wrike.TitleTemplate = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_IMPORTANCE")); v != "" {
		cfg.Wrike.Importance = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_STATUS")); v != "" {
		cfg.Wrike.Status = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_CUSTOM_STATUS")); v != "" {
		cfg.Wrike.CustomStatus = v
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_DUE_BUSINESS_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.Wrike.DueBusinessDays = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("WRIKE_RESPONSIBLES")); v != "" {
		cfg.Wrike.Responsibles = splitCSV(v)
	}
}

func splitCSV(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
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

	if c.Wrike.APIBase == "" {
		c.Wrike.APIBase = DefaultWrikeAPIBase
	}
	c.Wrike.APIBase = strings.TrimRight(c.Wrike.APIBase, "/")
	if c.Wrike.TitleTemplate == "" {
		c.Wrike.TitleTemplate = DefaultWrikeTitleTemplate
	}
	if c.Wrike.Importance == "" {
		c.Wrike.Importance = DefaultWrikeImportance
	}
	if c.Wrike.Status == "" {
		c.Wrike.Status = DefaultWrikeStatus
	}

	if c.Wrike.Enabled {
		if strings.TrimSpace(c.Wrike.Token) == "" {
			return errors.New("wrike.token (or WRIKE_TOKEN) is required when wrike.enabled is true")
		}
		if strings.TrimSpace(c.Wrike.FolderID) == "" {
			return errors.New("wrike.folder_id (or WRIKE_FOLDER_ID) is required when wrike.enabled is true")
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
