package transport

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
)

func TestStreamUntilEarlyAbort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("prefix-MARKER-"))
		_, _ = w.Write(bytes.Repeat([]byte("x"), 256*1024))
	}))
	defer srv.Close()

	c := NewDualClient(media.SettingsFromEnv())
	defer c.Close()

	resp, err := c.StreamUntil(context.Background(), srv.URL, nil, 1024*1024, func(acc []byte) bool {
		return bytes.Contains(acc, []byte("MARKER"))
	})
	if err != nil {
		t.Fatalf("StreamUntil failed: %v", err)
	}
	if !strings.Contains(string(resp.Body), "MARKER") {
		t.Fatalf("expected MARKER in body")
	}
	if len(resp.Body) >= 256*1024 {
		t.Fatalf("expected early abort before full body, got %d bytes", len(resp.Body))
	}
}

func TestDownloadToFileAndMaxBytes(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	c := NewDualClient(media.SettingsFromEnv())
	defer c.Close()

	dst := filepath.Join(t.TempDir(), "video.mp4")
	n, err := c.DownloadToFile(context.Background(), srv.URL, nil, dst, 2048, nil)
	if err != nil || n != 1024 {
		t.Fatalf("DownloadToFile failed: n=%d err=%v", n, err)
	}

	dst2 := filepath.Join(t.TempDir(), "too_big.mp4")
	_, err = c.DownloadToFile(context.Background(), srv.URL, nil, dst2, 512, nil)
	if !errors.Is(err, media.ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}
}
