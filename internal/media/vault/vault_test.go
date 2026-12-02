package vault

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLockAndUnlockRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	cookieDir := filepath.Join(tmp, "cookies")
	if err := os.MkdirAll(cookieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := "# Netscape HTTP Cookie File\n.instagram.com\tTRUE\t/\tTRUE\t0\tsessionid\tabc123\n"
	if err := os.WriteFile(filepath.Join(cookieDir, "instagram.txt"), []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}

	vaultPath := filepath.Join(tmp, "cookies.enc")
	n, err := Lock(cookieDir, vaultPath, "supersecret")
	if err != nil {
		t.Fatalf("Lock failed: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 file locked, got %d", n)
	}

	mem, err := UnlockToMemory(vaultPath, "supersecret")
	if err != nil {
		t.Fatalf("UnlockToMemory failed: %v", err)
	}
	if mem["instagram.txt"] != want {
		t.Fatalf("content mismatch: got %q, want %q", mem["instagram.txt"], want)
	}

	if _, err := UnlockToMemory(vaultPath, "wrongpass"); !errors.Is(err, ErrBadPass) {
		t.Fatalf("expected ErrBadPass, got %v", err)
	}

	outDir := filepath.Join(tmp, "restored")
	n, err = Unlock(vaultPath, outDir, "supersecret")
	if err != nil || n != 1 {
		t.Fatalf("Unlock failed: n=%d err=%v", n, err)
	}
	got, err := os.ReadFile(filepath.Join(outDir, "instagram.txt"))
	if err != nil || string(got) != want {
		t.Fatalf("restored file mismatch: %q, err=%v", string(got), err)
	}
}
