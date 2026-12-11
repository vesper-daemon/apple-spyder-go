package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/config"
	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
	"github.com/vesper-daemon/apple-spyder-go/internal/notifier"
	"github.com/vesper-daemon/apple-spyder-go/internal/store"
)

// FeedFetcher fetches an Apple Developer RSS feed.
type FeedFetcher interface {
	Fetch(ctx context.Context, feedURL string) (*feed.FeedResult, error)
}

// CheckReport summarizes the outcome of a single polling cycle.
type CheckReport struct {
	CheckedAt     time.Time      `json:"checked_at"`
	Seeded        bool           `json:"seeded"`
	TotalItems    int            `json:"total_items"`
	MatchedItems  int            `json:"matched_items"`
	NotifiedItems []feed.Release `json:"notified_items,omitempty"`
}

// Monitor polls Apple Developer Releases, filters matching products, deduplicates
// against persistent state, and pushes new updates to Discord.
type Monitor struct {
	mu       sync.Mutex
	cfg      *config.Config
	fetcher  FeedFetcher
	store    *store.Store
	notifier notifier.Notifier
	logger   *slog.Logger
}

// New creates a Monitor with all dependencies injected.
func New(cfg *config.Config, fetcher FeedFetcher, st *store.Store, n notifier.Notifier, logger *slog.Logger) *Monitor {
	if logger == nil {
		logger = slog.Default()
	}
	if n == nil {
		n = notifier.NoopNotifier{}
	}
	return &Monitor{
		cfg:      cfg,
		fetcher:  fetcher,
		store:    st,
		notifier: n,
		logger:   logger,
	}
}

// CheckOnce runs one full fetch -> filter -> notify -> persist cycle.
// Concurrent calls are serialized so manual HTTP triggers and the periodic
// scheduler never send duplicate notifications.
func (m *Monitor) CheckOnce(ctx context.Context) (*CheckReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	res, err := m.fetcher.Fetch(ctx, m.cfg.FeedURL)
	if err != nil {
		return nil, fmt.Errorf("fetch rss feed: %w", err)
	}

	report := &CheckReport{
		CheckedAt:  now,
		TotalItems: len(res.Releases),
	}

	// On first run, optionally seed existing entries so the channel isn't spammed with history.
	if !m.store.IsInitialized() && m.cfg.SeedOnFirstRun {
		var latestMatched *feed.Release
		for _, rel := range res.Releases {
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			if prod, ok := feed.MatchProduct(rel.Title, m.cfg.Products); ok {
				if m.cfg.IncludeBeta || !rel.IsBeta {
					report.MatchedItems++
					if latestMatched == nil {
						copied := rel
						copied.Product = prod
						latestMatched = &copied
					}
				}
			}
		}
		m.store.MarkInitialized()
		m.store.UpdateMeta(res.RawBuildDate, now)
		if err := m.store.Save(); err != nil {
			return nil, fmt.Errorf("save seeded state: %w", err)
		}

		report.Seeded = true
		if latestMatched != nil {
			m.logger.Info("seeded initial state without notifying",
				"total_items", len(res.Releases),
				"matched_items", report.MatchedItems,
				"latest_matched", latestMatched.Title,
			)
		} else {
			m.logger.Info("seeded initial state without notifying",
				"total_items", len(res.Releases),
				"matched_items", 0,
			)
		}
		return report, nil
	}

	// Collect all unseen matching releases.
	var pending []feed.Release
	for _, rel := range res.Releases {
		if m.store.HasSeen(rel.GUID) {
			continue
		}
		prod, ok := feed.MatchProduct(rel.Title, m.cfg.Products)
		if !ok {
			// Record unrelated items so we don't re-evaluate them later.
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			continue
		}
		if rel.IsBeta && !m.cfg.IncludeBeta {
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			continue
		}
		rel.Product = prod
		pending = append(pending, rel)
	}

	report.MatchedItems = len(pending)

	// RSS feeds are newest-first; reverse so Discord receives chronological order (oldest -> newest).
	slices.Reverse(pending)

	var notifyErr error
	for _, rel := range pending {
		m.logger.Info("new Apple release detected",
			"product", rel.Product,
			"title", rel.Title,
			"beta", rel.IsBeta,
			"published_at", rel.PublishedAt,
		)
		if err := m.notifier.SendRelease(ctx, rel); err != nil {
			notifyErr = fmt.Errorf("notify %q: %w", rel.Title, err)
			m.logger.Error("failed to send notification; will retry on next poll",
				"title", rel.Title,
				"error", err,
			)
			// Stop before marking failed item as seen so it is retried next cycle.
			break
		}
		m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
		report.NotifiedItems = append(report.NotifiedItems, rel)
	}

	m.store.MarkInitialized()
	m.store.UpdateMeta(res.RawBuildDate, now)
	if err := m.store.Save(); err != nil {
		return report, fmt.Errorf("save state: %w", err)
	}

	return report, notifyErr
}

// NotifyLatest fetches the RSS feed and sends the single most recent matching release
// to Discord regardless of whether it was already seen (handy for testing real embeds).
func (m *Monitor) NotifyLatest(ctx context.Context) (*feed.Release, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	res, err := m.fetcher.Fetch(ctx, m.cfg.FeedURL)
	if err != nil {
		return nil, fmt.Errorf("fetch rss feed: %w", err)
	}

	for _, rel := range res.Releases {
		prod, ok := feed.MatchProduct(rel.Title, m.cfg.Products)
		if !ok {
			continue
		}
		if rel.IsBeta && !m.cfg.IncludeBeta {
			continue
		}
		rel.Product = prod
		if err := m.notifier.SendRelease(ctx, rel); err != nil {
			return nil, fmt.Errorf("send latest release %q: %w", rel.Title, err)
		}
		return &rel, nil
	}

	return nil, fmt.Errorf("no matching release found in feed for products %v", m.cfg.Products)
}

// Status returns a lightweight status snapshot for health checks.
func (m *Monitor) Status() map[string]any {
	initialized, lastBuildDate, lastCheckAt, seenCount := m.store.Snapshot()
	return map[string]any{
		"status":          "ok",
		"initialized":     initialized,
		"products":        m.cfg.Products,
		"include_beta":    m.cfg.IncludeBeta,
		"poll_interval":   m.cfg.PollDuration().String(),
		"last_build_date": lastBuildDate,
		"last_check_at":   lastCheckAt,
		"seen_count":      seenCount,
	}
}
