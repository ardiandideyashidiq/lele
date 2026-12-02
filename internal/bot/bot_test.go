package bot

import (
	"path/filepath"
	"testing"
)

func TestStorageAllowDenyPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowed_chats.json")
	s := NewStorage(path, map[int64]struct{}{-1001: {}})

	if !s.IsAllowed(-1001) {
		t.Fatal("expected env chat ID to be allowed")
	}
	if s.IsAllowed(-1002) {
		t.Fatal("expected -1002 to be denied initially")
	}
	if err := s.Allow(-1002); err != nil {
		t.Fatalf("Allow failed: %v", err)
	}

	reloaded := NewStorage(path, nil)
	if !reloaded.IsAllowed(-1002) {
		t.Fatal("expected -1002 to persist across reload")
	}
	if err := reloaded.Deny(-1002); err != nil {
		t.Fatalf("Deny failed: %v", err)
	}
	if reloaded.IsAllowed(-1002) {
		t.Fatal("expected -1002 to be removed")
	}
}

func TestExtractURLs(t *testing.T) {
	text := "check https://x.com/u/status/1, and https://youtu.be/abc12345678! dup https://x.com/u/status/1"
	got := ExtractURLs(text, 10)
	if len(got) != 2 || got[0] != "https://x.com/u/status/1" || got[1] != "https://youtu.be/abc12345678" {
		t.Fatalf("unexpected URLs: %+v", got)
	}
}
