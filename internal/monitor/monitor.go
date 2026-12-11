package monitor

import (
	"context"
	"errors"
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
// against persistent state, and delivers new updates to all configured targets.
type Monitor struct {
	mu      sync.Mutex
	cfg     *config.Config
	fetcher FeedFetcher
	store   *store.Store
	targets []notifier.Target
	logger  *slog.Logger
}

// New creates a Monitor with one or more delivery targets (e.g. Wrike, Discord).
// Targets are executed in slice order, so placing Wrike before Discord lets Discord
// include the created Wrike task permalink in its embed.
func New(cfg *config.Config, fetcher FeedFetcher, st *store.Store, targets []notifier.Target, logger *slog.Logger) *Monitor {
	if logger == nil {
		logger = slog.Default()
	}
	return &Monitor{
		cfg:     cfg,
		fetcher: fetcher,
		store:   st,
		targets: targets,
		logger:  logger,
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

	// On first run, optionally seed existing entries so channels/Wrike aren't spammed with history.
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
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			continue
		}
		if rel.IsBeta && !m.cfg.IncludeBeta {
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			continue
		}
		rel.Product = prod
		if savedWrikeURL := m.store.PartialWrikeURL(rel.GUID); savedWrikeURL != "" {
			rel.WrikeTaskURL = savedWrikeURL
		}
		pending = append(pending, rel)
	}

	report.MatchedItems = len(pending)

	// RSS feeds are newest-first; reverse so targets receive chronological order (oldest -> newest).
	slices.Reverse(pending)

	var errs []error
	for i := range pending {
		rel := &pending[i]
		m.logger.Info("new Apple release detected",
			"product", rel.Product,
			"title", rel.Title,
			"version", rel.Version,
			"beta", rel.IsBeta,
			"published_at", rel.PublishedAt,
		)

		allSucceeded := true
		for _, target := range m.targets {
			if m.store.HasDeliveredTarget(rel.GUID, target.Name()) {
				continue
			}
			if err := target.SendRelease(ctx, rel); err != nil {
				allSucceeded = false
				errs = append(errs, fmt.Errorf("%s notify %q: %w", target.Name(), rel.Title, err))
				m.logger.Error("target delivery failed; will retry on next poll",
					"target", target.Name(),
					"title", rel.Title,
					"error", err,
				)
				continue
			}
			m.store.MarkTargetDelivered(rel.GUID, target.Name(), rel.WrikeTaskURL)
			m.logger.Info("delivered release to target",
				"target", target.Name(),
				"title", rel.Title,
				"wrike_url", rel.WrikeTaskURL,
			)
		}

		if allSucceeded {
			m.store.MarkSeen(rel.GUID, rel.Title, rel.PublishedAt)
			report.NotifiedItems = append(report.NotifiedItems, *rel)
		}
	}

	m.store.MarkInitialized()
	m.store.UpdateMeta(res.RawBuildDate, now)
	if err := m.store.Save(); err != nil {
		errs = append(errs, fmt.Errorf("save state: %w", err))
	}

	return report, errors.Join(errs...)
}

// LatestMatchingRelease fetches the RSS feed and returns the most recent release matching config filters.
func (m *Monitor) LatestMatchingRelease(ctx context.Context) (*feed.Release, error) {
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
		return &rel, nil
	}
	return nil, fmt.Errorf("no matching release found in feed for products %v", m.cfg.Products)
}

// NotifyLatest fetches the RSS feed and delivers the single most recent matching release
// to all configured targets regardless of whether it was already seen.
func (m *Monitor) NotifyLatest(ctx context.Context) (*feed.Release, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rel, err := m.LatestMatchingRelease(ctx)
	if err != nil {
		return nil, err
	}

	var errs []error
	for _, target := range m.targets {
		if err := target.SendRelease(ctx, rel); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", target.Name(), err))
		}
	}
	return rel, errors.Join(errs...)
}

// Status returns a lightweight status snapshot for health checks.
func (m *Monitor) Status() map[string]any {
	initialized, lastBuildDate, lastCheckAt, seenCount := m.store.Snapshot()
	targetNames := make([]string, 0, len(m.targets))
	for _, t := range m.targets {
		targetNames = append(targetNames, t.Name())
	}
	return map[string]any{
		"status":          "ok",
		"initialized":     initialized,
		"products":        m.cfg.Products,
		"include_beta":    m.cfg.IncludeBeta,
		"targets":         targetNames,
		"poll_interval":   m.cfg.PollDuration().String(),
		"last_build_date": lastBuildDate,
		"last_check_at":   lastCheckAt,
		"seen_count":      seenCount,
	}
}
