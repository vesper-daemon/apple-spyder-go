package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SeenRecord records a previously processed release entry.
type SeenRecord struct {
	Title       string    `json:"title"`
	PublishedAt time.Time `json:"published_at,omitempty"`
	RecordedAt  time.Time `json:"recorded_at"`
}

// State is the persisted JSON state stored on disk.
type State struct {
	Initialized   bool                  `json:"initialized"`
	LastBuildDate string                `json:"last_build_date,omitempty"`
	LastCheckAt   time.Time             `json:"last_check_at,omitempty"`
	Seen          map[string]SeenRecord `json:"seen"`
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
			Seen: make(map[string]SeenRecord),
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
	}

	return s, nil
}

// IsInitialized reports whether the store has already completed its initial run.
func (s *Store) IsInitialized() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Initialized
}

// HasSeen reports whether a release GUID has already been recorded.
func (s *Store) HasSeen(guid string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.state.Seen[guid]
	return ok
}

// MarkSeen records a release GUID in memory. Call Save to persist changes to disk.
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
