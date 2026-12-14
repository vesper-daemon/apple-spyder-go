package monitor

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
	"github.com/vesper-daemon/apple-spyder-go/internal/notifier"
	"github.com/vesper-daemon/apple-spyder-go/internal/store"
)

type stubFetcher struct {
	result *feed.FeedResult
	err    error
}

func (f *stubFetcher) Fetch(context.Context, string) (*feed.FeedResult, error) {
	return f.result, f.err
}

type stubTarget struct {
	name         string
	sent         []feed.Release
	err          error
	setWrikeLink string
}

func (n *stubTarget) Name() string { return n.name }

func (n *stubTarget) SendRelease(_ context.Context, rel *feed.Release) error {
	if n.err != nil {
		return n.err
	}
	if n.setWrikeLink != "" {
		rel.WrikeTaskURL = n.setWrikeLink
	}
	n.sent = append(n.sent, *rel)
	return nil
}

func TestMonitorSeedThenNotifyNewMacOSOnly(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	cfg := config.Default()
	cfg.Discord.Enabled = false
	cfg.Products = []string{"macOS"}
	cfg.IncludeBeta = true
	cfg.SeedOnFirstRun = true
	cfg.CutoffDays = 3

	fetcher := &stubFetcher{
		result: &feed.FeedResult{
			RawBuildDate: "Mon, 07 Dec 2026 10:00:00 PST",
			Releases: []feed.Release{
				{GUID: "old-macos", Title: "macOS 27.2 (26B55)", PublishedAt: now.Add(-48 * time.Hour)},
				{GUID: "old-ios", Title: "iOS 27.2 (24B55)", PublishedAt: now.Add(-48 * time.Hour)},
			},
		},
	}
	discord := &stubTarget{name: "discord"}
	mon := New(cfg, fetcher, st, []notifier.Target{discord}, nil)
	mon.nowFunc = func() time.Time { return now }

	// 1. First run should seed without spamming Discord.
	rep, err := mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("first CheckOnce: %v", err)
	}
	if !rep.Seeded {
		t.Fatal("expected first run to be seeded")
	}
	if len(discord.sent) != 0 {
		t.Fatalf("expected 0 notifications on seed run, got %d", len(discord.sent))
	}

	// 2. Second run with new macOS + new iOS releases should notify ONLY macOS (oldest first).
	fetcher.result = &feed.FeedResult{
		RawBuildDate: "Mon, 14 Dec 2026 10:00:00 PST",
		Releases: []feed.Release{
			{GUID: "new-macos-2", Title: "macOS 27.3 (26C65)", IsBeta: false, PublishedAt: now.Add(-1 * time.Hour)},
			{GUID: "new-ios", Title: "iOS 27.3 (24C65)", IsBeta: false, PublishedAt: now.Add(-2 * time.Hour)},
			{GUID: "new-macos-1", Title: "macOS 27.3 RC (26C60)", IsBeta: true, PublishedAt: now.Add(-3 * time.Hour)},
			{GUID: "old-macos", Title: "macOS 27.2 (26B55)", IsBeta: false, PublishedAt: now.Add(-48 * time.Hour)},
		},
	}

	rep, err = mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("second CheckOnce: %v", err)
	}
	if len(rep.NotifiedItems) != 2 {
		t.Fatalf("expected 2 notified items, got %d", len(rep.NotifiedItems))
	}
	if discord.sent[0].GUID != "new-macos-1" || discord.sent[1].GUID != "new-macos-2" {
		t.Fatalf("unexpected notification order: %+v", discord.sent)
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

func TestMonitorUpstreamProtectionsFingerprintSilentUpdateCutoffAndSyncOnly(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	st.MarkSeen("guid-existing", "macOS 27.2.1 (26B131)", now.Add(-24*time.Hour))
	st.MarkInitialized()

	cfg := config.Default()
	cfg.Discord.Enabled = false
	cfg.Products = []string{"macOS"}
	cfg.IncludeBeta = false
	cfg.CutoffDays = 3

	fetcher := &stubFetcher{
		result: &feed.FeedResult{
			Releases: []feed.Release{
				// Known GUID whose title was silently edited by Apple -> update silently, never re-notify.
				{GUID: "guid-existing", Title: "27.2.1 macOS (26B131)", PublishedAt: now.Add(-24 * time.Hour)},
				// Brand new GUID with identical fingerprint -> duplicate, never notify.
				{GUID: "guid-renamed", Title: "macOS 27.2.1 (26B131)", PublishedAt: now.Add(-1 * time.Hour)},
				// Older than 3-day cutoff -> store silently, never notify.
				{GUID: "guid-stale", Title: "macOS 26.5 (25E100)", PublishedAt: now.Add(-5 * 24 * time.Hour)},
				// Same version (27.2.1) but DIFFERENT hardware-specific build (26B135) -> MUST notify!
				{GUID: "guid-hw-build", Title: "macOS 27.2.1 (26B135)", PublishedAt: now.Add(-2 * time.Hour)},
			},
		},
	}

	discord := &stubTarget{name: "discord"}
	mon := New(cfg, fetcher, st, []notifier.Target{discord}, nil)
	mon.nowFunc = func() time.Time { return now }

	rep, err := mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("CheckOnce failed: %v", err)
	}
	if rep.SilentUpdated != 1 {
		t.Fatalf("expected 1 silent update, got %d", rep.SilentUpdated)
	}
	if rep.Duplicates != 1 {
		t.Fatalf("expected 1 duplicate, got %d", rep.Duplicates)
	}
	if rep.SkippedOld != 1 {
		t.Fatalf("expected 1 old skipped, got %d", rep.SkippedOld)
	}
	if len(discord.sent) != 1 || discord.sent[0].GUID != "guid-hw-build" {
		t.Fatalf("expected only guid-hw-build to notify, got %+v", discord.sent)
	}

	// SyncOnly mode must store new items silently without notifying.
	fetcher.result = &feed.FeedResult{
		Releases: []feed.Release{
			{GUID: "guid-existing", Title: "27.2.1 macOS (26B131)", PublishedAt: now.Add(-24 * time.Hour)},
			{GUID: "guid-sync-only", Title: "macOS 27.4 (26D10)", PublishedAt: now.Add(-10 * time.Minute)},
		},
	}
	rep, err = mon.CheckWithOptions(context.Background(), CheckOptions{SyncOnly: true})
	if err != nil {
		t.Fatalf("SyncOnly failed: %v", err)
	}
	if len(discord.sent) != 1 {
		t.Fatalf("expected no notification in SyncOnly mode, total sent=%d", len(discord.sent))
	}
	if !st.HasSeen("guid-sync-only") {
		t.Fatal("expected guid-sync-only to be recorded in state")
	}
}

func TestMonitorPartialFailureRetriesOnlyFailedTargetWithoutDuplicate(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	st.MarkSeen("seed-guid", "macOS 27.2 (26B55)", now.Add(-48*time.Hour))
	st.MarkInitialized()

	cfg := config.Default()
	cfg.Discord.Enabled = false
	cfg.Products = []string{"macOS"}
	cfg.IncludeBeta = false
	cfg.CutoffDays = 3

	fetcher := &stubFetcher{
		result: &feed.FeedResult{
			Releases: []feed.Release{
				{GUID: "seed-guid", Title: "macOS 27.2 (26B55)", PublishedAt: now.Add(-48 * time.Hour)},
				{GUID: "beta-1", Title: "macOS 27.4 beta 1 (26D1)", IsBeta: true, PublishedAt: now.Add(-1 * time.Hour)},
				{GUID: "stable-1", Title: "macOS 27.3.1 (26C70)", Version: "27.3.1", IsBeta: false, PublishedAt: now.Add(-1 * time.Hour)},
			},
		},
	}

	wrike := &stubTarget{name: "wrike", setWrikeLink: "https://www.wrike.com/open.htm?id=12345"}
	discord := &stubTarget{name: "discord", err: errors.New("discord 500")}
	mon := New(cfg, fetcher, st, []notifier.Target{wrike, discord}, nil)
	mon.nowFunc = func() time.Time { return now }

	// First attempt: Wrike succeeds, Discord fails.
	if _, err := mon.CheckOnce(context.Background()); err == nil {
		t.Fatal("expected error when discord fails")
	}
	if len(wrike.sent) != 1 {
		t.Fatalf("expected 1 wrike task created, got %d", len(wrike.sent))
	}
	if st.HasSeen("stable-1") {
		t.Fatal("stable-1 must not be marked fully seen while discord failed")
	}
	if !st.HasSeen("beta-1") {
		t.Fatal("filtered beta-1 should be marked seen")
	}

	// Recover Discord -> should NOT create a second Wrike task, and Discord should still receive the Wrike link!
	discord.err = nil
	rep, err := mon.CheckOnce(context.Background())
	if err != nil {
		t.Fatalf("retry CheckOnce failed: %v", err)
	}
	if len(wrike.sent) != 1 {
		t.Fatalf("expected NO duplicate wrike task on retry, got %d", len(wrike.sent))
	}
	if len(discord.sent) != 1 {
		t.Fatalf("expected 1 discord message on retry, got %d", len(discord.sent))
	}
	if discord.sent[0].WrikeTaskURL != "https://www.wrike.com/open.htm?id=12345" {
		t.Fatalf("expected saved WrikeTaskURL to be forwarded to Discord, got %q", discord.sent[0].WrikeTaskURL)
	}
	if len(rep.NotifiedItems) != 1 || !st.HasSeen("stable-1") {
		t.Fatalf("expected stable-1 to be fully seen after retry")
	}
}
