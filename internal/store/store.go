package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vesper-daemon/apple-spyder-go/internal/feed"
)

// SeenRecord records a fully processed release entry.
type SeenRecord struct {
	Title       string    `json:"title"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Status      string    `json:"status,omitempty"` // "sent", "silent", "duplicate"
	PublishedAt time.Time `json:"published_at,omitempty"`
	RecordedAt  time.Time `json:"recorded_at"`
	LastSeenAt  time.Time `json:"last_seen_at,omitempty"`
}

// PartialRecord tracks targets that already succeeded for a release whose delivery
// is still incomplete (preventing duplicate notifications/tasks on retry).
type PartialRecord struct {
	Delivered    []string `json:"delivered,omitempty"`
	WrikeTaskURL string   `json:"wrike_task_url,omitempty"`
}

// State is the persisted JSON state stored on disk.
type State struct {
	Initialized   bool                     `json:"initialized"`
	LastBuildDate string                   `json:"last_build_date,omitempty"`
	LastCheckAt   time.Time                `json:"last_check_at,omitempty"`
	Seen          map[string]SeenRecord    `json:"seen"`
	Fingerprints  map[string]string        `json:"fingerprints,omitempty"` // fingerprint -> guid
	Partial       map[string]PartialRecord `json:"partial,omitempty"`
}

// Store persists seen release GUIDs and fingerprints atomically to a JSON file.
type Store struct {
	mu    sync.RWMutex
	path  string
	state State
}

// Open loads an existing state file or initializes an empty store if it does not exist.
// Existing entries without fingerprints are automatically backfilled from their titles.
func Open(path string) (*Store, error) {
	s := &Store{
		path: path,
		state: State{
			Seen:         make(map[string]SeenRecord),
			Fingerprints: make(map[string]string),
			Partial:      make(map[string]PartialRecord),
		},
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("read state file %q: %w", path, err)
	}

	if len(data) > 0 {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("parse state file %q: %w", path, err)
		}
		if s.state.Seen == nil {
			s.state.Seen = make(map[string]SeenRecord)
		}
		if s.state.Fingerprints == nil {
			s.state.Fingerprints = make(map[string]string)
		}
		if s.state.Partial == nil {
			s.state.Partial = make(map[string]PartialRecord)
		}
		// Backfill fingerprints for legacy state files created before fingerprint tracking existed.
		for guid, rec := range s.state.Seen {
			fp := rec.Fingerprint
			if fp == "" && rec.Title != "" {
				if parsed, ok := feed.ParseReleaseTitle(rec.Title); ok {
					fp = parsed.Fingerprint
					rec.Fingerprint = fp
					s.state.Seen[guid] = rec
				}
			}
			if fp != "" {
				if _, exists := s.state.Fingerprints[fp]; !exists {
					s.state.Fingerprints[fp] = guid
				}
			}
		}
	}

	return s, nil
}

// IsInitialized reports whether the store has already completed its initial run.
func (s *Store) IsInitialized() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Initialized
}

// HasSeen reports whether a release GUID has already been fully processed.
func (s *Store) HasSeen(guid string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.state.Seen[guid]
	return ok
}

// GetSeen returns the stored SeenRecord for guid if present.
func (s *Store) GetSeen(guid string) (SeenRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.state.Seen[guid]
	return rec, ok
}

// HasFingerprint reports whether a canonical release fingerprint was already recorded
// under any GUID.
func (s *Store) HasFingerprint(fp string) bool {
	if fp == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.state.Fingerprints[fp]
	return ok
}

// AnyKnown reports whether any of the given GUIDs or fingerprints already exist in the store.
func (s *Store) AnyKnown(guids, fingerprints []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range guids {
		if _, ok := s.state.Seen[g]; ok {
			return true
		}
	}
	for _, fp := range fingerprints {
		if fp == "" {
			continue
		}
		if _, ok := s.state.Fingerprints[fp]; ok {
			return true
		}
	}
	return false
}

// SyncExisting silently updates a known GUID's metadata when Apple modifies its title or pubDate,
// and refreshes LastSeenAt so active feed items are never expired by TTL pruning.
// Returns (oldTitle, true) if title or publishedAt changed.
func (s *Store) SyncExisting(guid, title, fp string, publishedAt, now time.Time) (oldTitle string, changed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.state.Seen[guid]
	if !ok {
		return "", false
	}
	oldTitle = rec.Title
	rec.LastSeenAt = now.UTC()

	if rec.Title != title || !rec.PublishedAt.Equal(publishedAt) || (fp != "" && rec.Fingerprint != fp) {
		changed = rec.Title != title || !rec.PublishedAt.Equal(publishedAt)
		rec.Title = title
		rec.PublishedAt = publishedAt
		if fp != "" {
			rec.Fingerprint = fp
			if s.state.Fingerprints == nil {
				s.state.Fingerprints = make(map[string]string)
			}
			s.state.Fingerprints[fp] = guid
		}
	}
	s.state.Seen[guid] = rec
	return oldTitle, changed
}

// HasDeliveredTarget reports whether targetName already succeeded for guid in a partial attempt.
func (s *Store) HasDeliveredTarget(guid, targetName string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.state.Partial[guid]
	if !ok {
		return false
	}
	return slices.Contains(rec.Delivered, targetName)
}

// PartialWrikeURL returns any previously created Wrike task URL for an in-progress release.
func (s *Store) PartialWrikeURL(guid string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Partial[guid].WrikeTaskURL
}

// MarkTargetDelivered records that a single target succeeded for guid.
func (s *Store) MarkTargetDelivered(guid, targetName, wrikeTaskURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Partial == nil {
		s.state.Partial = make(map[string]PartialRecord)
	}
	rec := s.state.Partial[guid]
	if !slices.Contains(rec.Delivered, targetName) {
		rec.Delivered = append(rec.Delivered, targetName)
	}
	if wrikeTaskURL != "" {
		rec.WrikeTaskURL = wrikeTaskURL
	}
	s.state.Partial[guid] = rec
}

// MarkSeen records a release GUID as completely processed (default status "sent").
func (s *Store) MarkSeen(guid, title string, publishedAt time.Time) {
	var fp string
	if parsed, ok := feed.ParseReleaseTitle(title); ok {
		fp = parsed.Fingerprint
	}
	s.MarkSeenWithMeta(guid, title, fp, "sent", publishedAt, time.Now().UTC())
}

// MarkSeenWithMeta records a release GUID along with its fingerprint and status, and clears any partial record.
func (s *Store) MarkSeenWithMeta(guid, title, fp, status string, publishedAt, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Seen == nil {
		s.state.Seen = make(map[string]SeenRecord)
	}
	if s.state.Fingerprints == nil {
		s.state.Fingerprints = make(map[string]string)
	}
	nowUTC := now.UTC()
	s.state.Seen[guid] = SeenRecord{
		Title:       title,
		Fingerprint: fp,
		Status:      status,
		PublishedAt: publishedAt,
		RecordedAt:  nowUTC,
		LastSeenAt:  nowUTC,
	}
	if fp != "" {
		s.state.Fingerprints[fp] = guid
	}
	delete(s.state.Partial, guid)
}

// PruneExpired removes seen entries (and orphaned fingerprints) whose LastSeenAt/RecordedAt
// is older than ttlDays. Returns the number of pruned GUID records. No-op when ttlDays <= 0.
func (s *Store) PruneExpired(ttlDays int, now time.Time) int {
	if ttlDays <= 0 {
		return 0
	}
	cutoff := now.UTC().Add(-time.Duration(ttlDays) * 24 * time.Hour)

	s.mu.Lock()
	defer s.mu.Unlock()
	pruned := 0
	for guid, rec := range s.state.Seen {
		ref := rec.LastSeenAt
		if ref.IsZero() {
			ref = rec.RecordedAt
		}
		if !ref.IsZero() && ref.Before(cutoff) {
			delete(s.state.Seen, guid)
			pruned++
		}
	}
	if pruned > 0 && len(s.state.Fingerprints) > 0 {
		for fp, guid := range s.state.Fingerprints {
			if _, ok := s.state.Seen[guid]; !ok {
				delete(s.state.Fingerprints, fp)
			}
		}
	}
	return pruned
}

// MarkInitialized marks the store as initialized.
func (s *Store) MarkInitialized() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Initialized = true
}

// UpdateMeta updates the last feed build date and check timestamp.
func (s *Store) UpdateMeta(lastBuildDate string, checkedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if lastBuildDate != "" {
		s.state.LastBuildDate = lastBuildDate
	}
	s.state.LastCheckAt = checkedAt.UTC()
}

// Snapshot returns a read-only summary of current store metadata.
func (s *Store) Snapshot() (initialized bool, lastBuildDate string, lastCheckAt time.Time, seenCount int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Initialized, s.state.LastBuildDate, s.state.LastCheckAt, len(s.state.Seen)
}

// Save atomically writes the state JSON file to disk.
func (s *Store) Save() error {
	s.mu.RLock()
	data, err := json.MarshalIndent(s.state, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create state directory %q: %w", dir, err)
		}
	}

	tmpPath := s.path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit state file: %w", err)
	}
	return nil
}
