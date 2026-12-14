package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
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

// CheckOptions controls behavior for a single check cycle.
type CheckOptions struct {
	// SyncOnly records all feed items and fingerprints into state without sending any notifications.
	SyncOnly bool
}

// CheckReport summarizes the outcome of a single polling cycle.
type CheckReport struct {
	CheckedAt     time.Time      `json:"checked_at"`
	Seeded        bool           `json:"seeded"`
	SyncOnly      bool           `json:"sync_only,omitempty"`
	TotalItems    int            `json:"total_items"`
	MatchedItems  int            `json:"matched_items"`
	SilentUpdated int            `json:"silent_updated,omitempty"`
	Duplicates    int            `json:"duplicates,omitempty"`
	SkippedOld    int            `json:"skipped_old,omitempty"`
	PrunedExpired int            `json:"pruned_expired,omitempty"`
	NotifiedItems []feed.Release `json:"notified_items,omitempty"`
}

// Monitor polls Apple Developer Releases, filters matching products, deduplicates
// against persistent state (by GUID + canonical fingerprint), and delivers new updates
// to all configured targets.
type Monitor struct {
	mu      sync.Mutex
	cfg     *config.Config
	fetcher FeedFetcher
	store   *store.Store
	targets []notifier.Target
	logger  *slog.Logger
	nowFunc func() time.Time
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
		nowFunc: func() time.Time { return time.Now().UTC() },
	}
}

// CheckOnce runs one full fetch -> filter -> notify -> persist cycle.
func (m *Monitor) CheckOnce(ctx context.Context) (*CheckReport, error) {
	return m.CheckWithOptions(ctx, CheckOptions{})
}

// CheckWithOptions runs one check cycle with explicit options (e.g. SyncOnly).
// Concurrent calls are serialized so manual HTTP triggers and the periodic
// scheduler never send duplicate notifications.
func (m *Monitor) CheckWithOptions(ctx context.Context, opts CheckOptions) (*CheckReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFunc().UTC()
	res, err := m.fetcher.Fetch(ctx, m.cfg.FeedURL)
	if err != nil {
		return nil, fmt.Errorf("fetch rss feed: %w", err)
	}

	report := &CheckReport{
		CheckedAt:  now,
		SyncOnly:   opts.SyncOnly,
		TotalItems: len(res.Releases),
	}

	if len(res.Releases) == 0 {
		m.logger.Warn("no entries found in RSS feed")
		return report, nil
	}

	// Copy & sort chronologically (oldest first, matching Hackl0us/apple-spyder).
	releases := make([]feed.Release, len(res.Releases))
	copy(releases, res.Releases)
	sort.SliceStable(releases, func(i, j int) bool {
		ti, tj := releases[i].PublishedAt, releases[j].PublishedAt
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return releases[i].Title < releases[j].Title
	})

	// Detect empty/wiped store (no GUID or fingerprint from this feed exists in state).
	guids := make([]string, len(releases))
	fps := make([]string, len(releases))
	for i, r := range releases {
		guids[i] = r.GUID
		fps[i] = r.Fingerprint
	}
	seedMode := (!m.store.IsInitialized() || !m.store.AnyKnown(guids, fps)) && m.cfg.SeedOnFirstRun

	if seedMode {
		var latestMatched *feed.Release
		for _, rel := range releases {
			fp := ensureFingerprint(rel)
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "silent", rel.PublishedAt, now)
			if prod, ok := feed.MatchProduct(rel.Title, m.cfg.Products); ok {
				if m.cfg.IncludeBeta || !rel.IsBeta {
					report.MatchedItems++
					copied := rel
					copied.Product = prod
					latestMatched = &copied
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
				"total_items", len(releases),
				"matched_items", report.MatchedItems,
				"latest_matched", latestMatched.Title,
			)
		} else {
			m.logger.Info("seeded initial state without notifying",
				"total_items", len(releases),
				"matched_items", 0,
			)
		}
		return report, nil
	}

	// Process entries oldest-first: sync known GUIDs silently; deduplicate unknown GUIDs by fingerprint;
	// apply cutoff age check; notify only recent unseen matching releases.
	var pending []feed.Release
	batchFingerprints := make(map[string]struct{})

	for _, rel := range releases {
		fp := ensureFingerprint(rel)
		rel.Fingerprint = fp

		// 1. Known GUID: update title/pubDate/fingerprint silently, never re-push.
		if m.store.HasSeen(rel.GUID) {
			if oldTitle, changed := m.store.SyncExisting(rel.GUID, rel.Title, fp, rel.PublishedAt, now); changed {
				report.SilentUpdated++
				m.logger.Info("silently updated known GUID",
					"guid", rel.GUID,
					"old_title", oldTitle,
					"new_title", rel.Title,
				)
			}
			continue
		}

		// 2. Unknown GUID whose fingerprint was already seen (GUID changed or same release repeated):
		// record silently as duplicate, never re-push.
		if fp != "" {
			_, seenInBatch := batchFingerprints[fp]
			if m.store.HasFingerprint(fp) || seenInBatch {
				report.Duplicates++
				m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "duplicate", rel.PublishedAt, now)
				m.logger.Info("ignored duplicate release under new GUID",
					"guid", rel.GUID,
					"title", rel.Title,
					"fingerprint", fp,
				)
				continue
			}
			batchFingerprints[fp] = struct{}{}
		}

		// 3. Filter by configured products & beta toggle.
		prod, ok := feed.MatchProduct(rel.Title, m.cfg.Products)
		if !ok {
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "silent", rel.PublishedAt, now)
			continue
		}
		if rel.IsBeta && !m.cfg.IncludeBeta {
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "silent", rel.PublishedAt, now)
			continue
		}

		// 4. SyncOnly mode or outside cutoff age window: store silently without notifying.
		if opts.SyncOnly {
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "silent", rel.PublishedAt, now)
			continue
		}
		if !m.isPushable(rel, now) {
			report.SkippedOld++
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, fp, "silent", rel.PublishedAt, now)
			m.logger.Info("stored stale/undated release silently (outside cutoff_days)",
				"title", rel.Title,
				"published_at", rel.PublishedAt,
				"cutoff_days", m.cfg.CutoffDays,
			)
			continue
		}

		rel.Product = prod
		if savedWrikeURL := m.store.PartialWrikeURL(rel.GUID); savedWrikeURL != "" {
			rel.WrikeTaskURL = savedWrikeURL
		}
		pending = append(pending, rel)
	}

	report.MatchedItems = len(pending)

	var errs []error
	for i := range pending {
		rel := &pending[i]
		m.logger.Info("new Apple release detected",
			"product", rel.Product,
			"title", rel.Title,
			"version", rel.Version,
			"build", rel.Build,
			"fingerprint", rel.Fingerprint,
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
			m.store.MarkSeenWithMeta(rel.GUID, rel.Title, rel.Fingerprint, "sent", rel.PublishedAt, now)
			report.NotifiedItems = append(report.NotifiedItems, *rel)
		}
	}

	report.PrunedExpired = m.store.PruneExpired(m.cfg.StateTTLDays, now)
	m.store.MarkInitialized()
	m.store.UpdateMeta(res.RawBuildDate, now)
	if err := m.store.Save(); err != nil {
		errs = append(errs, fmt.Errorf("save state: %w", err))
	}

	return report, errors.Join(errs...)
}

func (m *Monitor) isPushable(rel feed.Release, now time.Time) bool {
	if m.cfg.CutoffDays <= 0 {
		return true
	}
	if rel.PublishedAt.IsZero() {
		return false
	}
	cutoff := now.Add(-time.Duration(m.cfg.CutoffDays) * 24 * time.Hour)
	return !rel.PublishedAt.Before(cutoff)
}

func ensureFingerprint(rel feed.Release) string {
	if rel.Fingerprint != "" {
		return rel.Fingerprint
	}
	if parsed, ok := feed.ParseReleaseTitle(rel.Title); ok {
		return parsed.Fingerprint
	}
	return ""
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
		"cutoff_days":     m.cfg.CutoffDays,
		"state_ttl_days":  m.cfg.StateTTLDays,
		"targets":         targetNames,
		"poll_interval":   m.cfg.PollDuration().String(),
		"last_build_date": lastBuildDate,
		"last_check_at":   lastCheckAt,
		"seen_count":      seenCount,
	}
}
