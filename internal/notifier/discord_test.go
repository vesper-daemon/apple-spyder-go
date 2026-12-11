package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDiscordSendReleaseAndRateLimitRetry(t *testing.T) {
	var attempts atomic.Int32
	var receivedAuth string
	var receivedPath string
	var receivedPayload discordMessagePayload

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := attempts.Add(1)
			receivedAuth = r.Header.Get("Authorization")
			receivedPath = r.URL.Path

			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"retry_after": 0.01, "message": "rate limited"}`)),
				}, nil
			}

			if err := json.NewDecoder(r.Body).Decode(&receivedPayload); err != nil {
				t.Errorf("decode payload: %v", err)
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(bytes.NewBufferString(`bad request`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"id":"999"}`)),
			}, nil
		}),
	}

	client := NewDiscordClient(httpClient, "https://discord.example/api/v10", "Bot secret-token", "11223344", "@here Please update!")
	rel := &feed.Release{
		GUID:            "guid-1",
		Title:           "macOS 27.3 (26C65)",
		Product:         "macOS",
		Version:         "27.3",
		Build:           "26C65",
		IsBeta:          false,
		Link:            "https://developer.apple.com/news/releases/release-1/",
		ReleaseNotesURL: "https://developer.apple.com/go/?id=macos-27_3-rn",
		WrikeTaskURL:    "https://www.wrike.com/open.htm?id=999999",
		PublishedAt:     time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC),
	}

	if err := client.SendRelease(context.Background(), rel); err != nil {
		t.Fatalf("SendRelease failed: %v", err)
	}

	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 rate limit retry), got %d", attempts.Load())
	}
	if receivedAuth != "Bot secret-token" {
		t.Errorf("expected normalized Bot auth header, got %q", receivedAuth)
	}
	if receivedPath != "/api/v10/channels/11223344/messages" {
		t.Errorf("unexpected endpoint path: %q", receivedPath)
	}
	wantContent := "@here Please update!\nWrike Task: https://www.wrike.com/open.htm?id=999999"
	if receivedPayload.Content != wantContent {
		t.Errorf("expected content %q, got %q", wantContent, receivedPayload.Content)
	}
	if receivedPayload.AllowedMentions == nil || len(receivedPayload.AllowedMentions.Parse) == 0 {
		t.Errorf("expected allowed_mentions to be populated when mention is set")
	}
	if len(receivedPayload.Embeds) != 1 {
		t.Fatalf("expected 1 embed, got %d", len(receivedPayload.Embeds))
	}
	if receivedPayload.Embeds[0].Color != colorStable {
		t.Errorf("expected stable green color %#x, got %#x", colorStable, receivedPayload.Embeds[0].Color)
	}
	if receivedPayload.Embeds[0].Footer == nil || receivedPayload.Embeds[0].Footer.Text != "Cyra • macOS Update Notice" {
		t.Errorf("expected Cyra footer, got %+v", receivedPayload.Embeds[0].Footer)
	}
}
