package store

import (
	"os"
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
	if !reloaded.HasFingerprint("macos|27.3|rc||26c60") {
		t.Fatal("expected fingerprint to be present after reload")
	}
	if reloaded.HasSeen("guid-2") {
		t.Fatal("did not expect guid-2 to be present")
	}
}

func TestLegacyBackfillAndTTLPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	legacy := `{
		"initialized": true,
		"seen": {
			"old-guid": {"title": "macOS 15.0 (24A1)", "recorded_at": "2024-01-01T00:00:00Z"},
			"fresh-guid": {"title": "macOS 27.2.1 (26B131)", "recorded_at": "2026-12-10T00:00:00Z"}
		}
	}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatalf("write legacy state: %v", err)
	}

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy state: %v", err)
	}
	if !s.HasFingerprint("macos|27.2.1|||26b131") {
		t.Fatal("expected legacy entry fingerprint to be backfilled")
	}

	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	pruned := s.PruneExpired(365, now)
	if pruned != 1 {
		t.Fatalf("expected 1 pruned record, got %d", pruned)
	}
	if s.HasSeen("old-guid") || s.HasFingerprint("macos|15.0|||24a1") {
		t.Fatal("expected expired old-guid and its fingerprint to be removed")
	}
	if !s.HasSeen("fresh-guid") || !s.HasFingerprint("macos|27.2.1|||26b131") {
		t.Fatal("expected fresh-guid to remain")
	}
}
