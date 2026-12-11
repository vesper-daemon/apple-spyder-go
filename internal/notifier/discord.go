package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
)

const (
	colorStable = 0x34C759 // Apple Green
	colorBeta   = 0xFF9500 // Apple Orange
	colorInfo   = 0x007AFF // Apple Blue

	maxRateLimitRetries = 3
)

// Target delivers a release notification to a named downstream service (e.g. "wrike", "discord").
// Implementations may enrich rel (for example, Wrike populates rel.WrikeTaskURL for downstream targets).
type Target interface {
	Name() string
	SendRelease(ctx context.Context, rel *feed.Release) error
}

// DiscordClient sends messages to a Discord channel using a Bot token over Discord REST API v10.
type DiscordClient struct {
	httpClient *http.Client
	apiBase    string
	botToken   string
	channelID  string
	mention    string
}

type discordMessagePayload struct {
	Content         string                  `json:"content,omitempty"`
	Embeds          []discordEmbed          `json:"embeds,omitempty"`
	AllowedMentions *discordAllowedMentions `json:"allowed_mentions,omitempty"`
}

type discordAllowedMentions struct {
	Parse []string `json:"parse"`
}

type discordEmbed struct {
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	URL         string              `json:"url,omitempty"`
	Color       int                 `json:"color,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
	Fields      []discordEmbedField `json:"fields,omitempty"`
	Footer      *discordEmbedFooter `json:"footer,omitempty"`
}

type discordEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

type discordEmbedFooter struct {
	Text string `json:"text"`
}

type rateLimitResponse struct {
	RetryAfter float64 `json:"retry_after"`
	Message    string  `json:"message"`
}

// NewDiscordClient creates a Discord REST API notifier backed by an existing Discord Bot token.
func NewDiscordClient(httpClient *http.Client, apiBase, botToken, channelID, mention string) *DiscordClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	token := strings.TrimSpace(botToken)
	token = strings.TrimPrefix(token, "Bot ")
	token = strings.TrimSpace(token)

	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = "https://discord.com/api/v10"
	}

	return &DiscordClient{
		httpClient: httpClient,
		apiBase:    base,
		botToken:   token,
		channelID:  strings.TrimSpace(channelID),
		mention:    strings.TrimSpace(mention),
	}
}

// Name identifies this notifier target.
func (d *DiscordClient) Name() string { return "discord" }

// SendRelease posts a formatted Apple release embed to the configured Discord channel.
func (d *DiscordClient) SendRelease(ctx context.Context, rel *feed.Release) error {
	payload := d.buildReleasePayload(*rel)
	return d.postMessage(ctx, payload)
}

// SendTestMessage posts a verification embed to confirm the Discord bot token and channel work.
func (d *DiscordClient) SendTestMessage(ctx context.Context) error {
	payload := discordMessagePayload{
		Embeds: []discordEmbed{
			{
				Title:       "Cyra Connected",
				Description: "Cyra is configured and ready to send macOS update notices to this channel.",
				Color:       colorInfo,
				Timestamp:   time.Now().UTC().Format(time.RFC3339),
				Footer: &discordEmbedFooter{
					Text: "Cyra • Test Notification",
				},
			},
		},
	}
	return d.postMessage(ctx, payload)
}

func (d *DiscordClient) buildReleasePayload(rel feed.Release) discordMessagePayload {
	releaseType := "Stable Release"
	emoji := "🍎"
	color := colorStable
	if rel.IsBeta {
		releaseType = "Beta / RC"
		emoji = "🧪"
		color = colorBeta
	}

	productName := rel.Product
	if productName == "" {
		productName = "Apple Software"
	}

	fields := []discordEmbedField{
		{
			Name:   "Type",
			Value:  releaseType,
			Inline: true,
		},
	}
	if rel.Build != "" {
		fields = append(fields, discordEmbedField{
			Name:   "Build",
			Value:  fmt.Sprintf("`%s`", rel.Build),
			Inline: true,
		})
	}

	if rel.WrikeTaskURL != "" {
		fields = append(fields, discordEmbedField{
			Name:   "Wrike Confirmation Task",
			Value:  fmt.Sprintf("[Open Wrike Task](%s)", rel.WrikeTaskURL),
			Inline: false,
		})
	}

	var links []string
	if rel.Link != "" {
		links = append(links, fmt.Sprintf("[Release Page](%s)", rel.Link))
	}
	if rel.ReleaseNotesURL != "" {
		links = append(links, fmt.Sprintf("[Release Notes](%s)", rel.ReleaseNotesURL))
	}
	if rel.DownloadsURL != "" {
		links = append(links, fmt.Sprintf("[Downloads](%s)", rel.DownloadsURL))
	}
	if len(links) > 0 {
		fields = append(fields, discordEmbedField{
			Name:   "Apple References",
			Value:  strings.Join(links, " • "),
			Inline: false,
		})
	}

	description := fmt.Sprintf("A new **%s** update is available. Please update your MacBook.", productName)
	if rel.WrikeTaskURL != "" {
		description = fmt.Sprintf("A new **%s** update is available. Please update your MacBook and complete the Wrike confirmation task.", productName)
	}

	embed := discordEmbed{
		Title:       fmt.Sprintf("%s %s", emoji, rel.Title),
		Description: description,
		URL:         rel.Link,
		Color:       color,
		Fields:      fields,
		Footer: &discordEmbedFooter{
			Text: "Cyra • macOS Update Notice",
		},
	}
	if !rel.PublishedAt.IsZero() {
		embed.Timestamp = rel.PublishedAt.UTC().Format(time.RFC3339)
	}

	content := d.mention
	if rel.WrikeTaskURL != "" {
		if content != "" {
			content = content + "\nWrike Task: " + rel.WrikeTaskURL
		} else {
			content = "Wrike Task: " + rel.WrikeTaskURL
		}
	}

	payload := discordMessagePayload{
		Content: content,
		Embeds:  []discordEmbed{embed},
	}
	if content != "" {
		payload.AllowedMentions = &discordAllowedMentions{
			Parse: []string{"everyone", "roles", "users"},
		}
	}
	return payload
}

func (d *DiscordClient) postMessage(ctx context.Context, payload discordMessagePayload) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal discord payload: %w", err)
	}

	endpoint := fmt.Sprintf("%s/channels/%s/messages", d.apiBase, d.channelID)

	for attempt := 0; attempt <= maxRateLimitRetries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return fmt.Errorf("create discord request: %w", err)
		}
		req.Header.Set("Authorization", "Bot "+d.botToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Cyra (https://github.com/vesper-daemon/apple-spyder-go, 1.0)")

		resp, err := d.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("send discord message: %w", err)
		}

		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}

		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRateLimitRetries {
			wait := parseRetryAfter(resp.Header.Get("Retry-After"), respBody)
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}

		return fmt.Errorf("discord api error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	return fmt.Errorf("discord api rate limit exceeded after %d retries", maxRateLimitRetries)
}

func parseRetryAfter(headerVal string, body []byte) time.Duration {
	var rl rateLimitResponse
	if err := json.Unmarshal(body, &rl); err == nil && rl.RetryAfter > 0 {
		return time.Duration(rl.RetryAfter*1000)*time.Millisecond + 100*time.Millisecond
	}
	if headerVal != "" {
		if secs, err := strconv.ParseFloat(strings.TrimSpace(headerVal), 64); err == nil && secs > 0 {
			return time.Duration(secs*1000)*time.Millisecond + 100*time.Millisecond
		}
	}
	return 2 * time.Second
}

// NoopNotifier discards notifications (useful when all notifiers are disabled).
type NoopNotifier struct{}

func (NoopNotifier) Name() string                                  { return "noop" }
func (NoopNotifier) SendRelease(context.Context, *feed.Release) error { return nil }
func (NoopNotifier) SendTestMessage(context.Context) error         { return nil }
