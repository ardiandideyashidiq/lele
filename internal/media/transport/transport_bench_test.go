package transport

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
)

func BenchmarkDownloadToFile(b *testing.B) {
	payload := bytes.Repeat([]byte("A"), 256*1024) // 256 KiB
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	c := NewDualClient(media.SettingsFromEnv())
	defer c.Close()

	dst := filepath.Join(b.TempDir(), "bench.mp4")
	ctx := context.Background()

	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.DownloadToFile(ctx, srv.URL, nil, dst, 1024*1024, nil); err != nil {
			b.Fatal(err)
		}
	}
}
