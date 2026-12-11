package monitor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
	"github.com/vesper-daemon/apple-spyder-go/internal/store"
)

type stubFetcher struct {
	result *feed.FeedResult
	err    error
}

func (f *stubFetcher) Fetch(context.Context, string) (*feed.FeedResult, error) {
	return f.result, f.err
}

type stubNotifier struct {
	sent []feed.Release
	err  error
}

func (n *stubNotifier) SendRelease(_ context.Context, rel feed.Release) error {
	if n.err != nil {
		return n.err
	}
	n.sent = append(n.sent, rel)
	return nil
}

func (n *stubNotifier) SendTestMessage(context.Context) error { return n.err }

func TestMonitorSeedThenNotifyNewMacOSOnly(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}

	cfg := config.Default()
	cfg.Discord.Enabled = false
	cfg.Products = []string{"macOS"}
	cfg.IncludeBeta = true
	cfg.SeedOnFirstRun = true

	fetcher := &stubFetcher{
		result: &feed.FeedResult{
			RawBuildDate: "Mon, 07 Dec 2026 10:00:00 PST",
			Releases: []feed.Release{
				{GUID: "old-macos", Title: "macOS 27.2 (26B55)", PublishedAt: time.Now().Add(-24 * time.Hour)},
				{GUID: "old-ios", Title: "iOS 27.2 (24B55)", PublishedAt: time.Now().Add(-24 * time.Hour)},
			},
		},
	}
	notif := &stubNotifier{}
	mon := New(cfg, fetcher, st, notif, nil)

	// 1. First run should seed without spamming Discord.
	rep, err := mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("first CheckOnce: %v", err)
	}
	if !rep.Seeded {
		t.Fatal("expected first run to be seeded")
	}
	if len(notif.sent) != 0 {
		t.Fatalf("expected 0 notifications on seed run, got %d", len(notif.sent))
	}

	// 2. Second run with new macOS + new iOS releases should notify ONLY macOS (oldest first).
	fetcher.result = &feed.FeedResult{
		RawBuildDate: "Thu, 10 Dec 2026 10:00:00 PST",
		Releases: []feed.Release{
			{GUID: "new-macos-2", Title: "macOS 27.3 (26C65)", IsBeta: false},
			{GUID: "new-ios", Title: "iOS 27.3 (24C65)", IsBeta: false},
			{GUID: "new-macos-1", Title: "macOS 27.3 RC (26C60)", IsBeta: true},
			{GUID: "old-macos", Title: "macOS 27.2 (26B55)", IsBeta: false},
		},
	}

	rep, err = mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("second CheckOnce: %v", err)
	}
	if len(rep.NotifiedItems) != 2 {
		t.Fatalf("expected 2 notified items, got %d", len(rep.NotifiedItems))
	}
	// Chronological order: RC first, then stable release.
	if notif.sent[0].GUID != "new-macos-1" || notif.sent[1].GUID != "new-macos-2" {
		t.Fatalf("unexpected notification order: %+v", notif.sent)
	}

	// 3. Third run with same feed should send nothing.
	rep, err = mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("third CheckOnce: %v", err)
	}
	if len(rep.NotifiedItems) != 0 {
		t.Fatalf("expected 0 duplicate notifications, got %d", len(rep.NotifiedItems))
	}
}

func TestMonitorFailureDoesNotMarkSeenAndRetries(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	st.MarkInitialized()

	cfg := config.Default()
	cfg.Discord.Enabled = false
	cfg.Products = []string{"macOS"}
	cfg.IncludeBeta = false

	fetcher := &stubFetcher{
		result: &feed.FeedResult{
			Releases: []feed.Release{
				{GUID: "beta-1", Title: "macOS 27.4 beta 1 (26D1)", IsBeta: true},
				{GUID: "stable-1", Title: "macOS 27.3.1 (26C70)", IsBeta: false},
			},
		},
	}
	notif := &stubNotifier{err: errors.New("discord 500")}
	mon := New(cfg, fetcher, st, notif, nil)

	// Should fail to notify stable-1 and NOT mark it seen; beta-1 should be skipped because IncludeBeta=false.
	if _, err := mon.CheckOnce(context.Background()); err == nil {
		t.Fatal("expected error when notifier fails")
	}
	if st.HasSeen("stable-1") {
		t.Fatal("stable-1 must not be marked seen after delivery failure")
	}
	if !st.HasSeen("beta-1") {
		t.Fatal("filtered beta-1 should be marked seen")
	}

	// Recover notifier -> stable-1 should be delivered on retry!
	notif.err = nil
	rep, err := mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("retry CheckOnce failed: %v", err)
	}
	if len(rep.NotifiedItems) != 1 || rep.NotifiedItems[0].GUID != "stable-1" {
		t.Fatalf("expected stable-1 to be sent on retry, got %+v", rep.NotifiedItems)
	}
}
