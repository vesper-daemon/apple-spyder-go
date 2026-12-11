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
)

// SeenRecord records a fully processed release entry.
type SeenRecord struct {
	Title       string    `json:"title"`
	PublishedAt time.Time `json:"published_at,omitempty"`
	RecordedAt  time.Time `json:"recorded_at"`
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
	Partial       map[string]PartialRecord `json:"partial,omitempty"`
}

// Store persists seen release GUIDs atomically to a JSON file.
type Store struct {
	mu    sync.RWMutex
	path  string
	state State
}

// Open loads an existing state file or initializes an empty store if it does not exist.
func Open(path string) (*Store, error) {
	s := &Store{
		path: path,
		state: State{
			Seen:    make(map[string]SeenRecord),
			Partial: make(map[string]PartialRecord),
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
		if s.state.Partial == nil {
			s.state.Partial = make(map[string]PartialRecord)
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

// MarkSeen records a release GUID as completely processed and clears any partial record.
func (s *Store) MarkSeen(guid, title string, publishedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Seen == nil {
		s.state.Seen = make(map[string]SeenRecord)
	}
	s.state.Seen[guid] = SeenRecord{
		Title:       title,
		PublishedAt: publishedAt,
		RecordedAt:  time.Now().UTC(),
	}
	delete(s.state.Partial, guid)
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
