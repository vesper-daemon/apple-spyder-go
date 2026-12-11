package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestStorePersistAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "state.json")

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open new store: %v", err)
	}
	if s.IsInitialized() {
		t.Fatal("expected new store to be uninitialized")
	}

	pub := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	s.MarkSeen("guid-1", "macOS 27.3 RC (26C60)", pub)
	s.MarkInitialized()
	s.UpdateMeta("Thu, 10 Dec 2026 10:00:00 PST", pub)

	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Open(path)
	if err != nil {
		t.Fatalf("Open reloaded store: %v", err)
	}
	if !reloaded.IsInitialized() {
		t.Fatal("expected reloaded store to be initialized")
	}
	if !reloaded.HasSeen("guid-1") {
		t.Fatal("expected guid-1 to be present after reload")
	}
	if reloaded.HasSeen("guid-2") {
		t.Fatal("did not expect guid-2 to be present")
	}
}
