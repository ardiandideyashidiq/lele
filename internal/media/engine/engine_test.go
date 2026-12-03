package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/cache"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
	"github.com/ardiandideyashidiq/lele/internal/media/transport"
)

type slowResolver struct {
	calls atomic.Int32
	delay time.Duration
}

func (s *slowResolver) Name() string              { return "slow_test" }
func (s *slowResolver) Platform() media.Platform  { return media.PlatformX }
func (s *slowResolver) CanHandle(string) bool     { return true }
func (s *slowResolver) Resolve(_ context.Context, _ *registry.ResolveContext, rawURL string) (*media.MediaResult, error) {
	s.calls.Add(1)
	time.Sleep(s.delay)
	return &media.MediaResult{
		Platform: media.PlatformX,
		Caption:  "ok",
	}, nil
}

type fakeDLClient struct {
	transport.Client
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
	delay       time.Duration
}

func (f *fakeDLClient) DownloadToFile(_ context.Context, _ string, _ map[string]string, _ string, _ int64, onProgress transport.ProgressFunc) (int64, error) {
	cur := f.inFlight.Add(1)
	for {
		prev := f.maxInFlight.Load()
		if cur <= prev || f.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	time.Sleep(f.delay)
	if onProgress != nil {
		onProgress(100, 100)
	}
	f.inFlight.Add(-1)
	return 100, nil
}

func TestEngineResolveSingleflight(t *testing.T) {
	res := &slowResolver{delay: 40 * time.Millisecond}
	eng := &Engine{
		Settings: media.Settings{CacheEnabled: true},
		Cache:    cache.NewLinkCache(time.Minute),
		Registry: registry.New([]registry.Resolver{res}, false),
	}

	const n = 5
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			got, err := eng.Resolve(context.Background(), "https://x.com/test/status/1")
			if err != nil {
				t.Errorf("Resolve error: %v", err)
				return
			}
			if got.Caption != "ok" {
				t.Errorf("got caption %q, want ok", got.Caption)
			}
		}()
	}
	wg.Wait()

	if got := res.calls.Load(); got != 1 {
		t.Fatalf("expected 1 upstream resolve call (singleflight), got %d", got)
	}
}

func TestEngineDownloadConcurrent(t *testing.T) {
	fc := &fakeDLClient{delay: 30 * time.Millisecond}
	eng := &Engine{
		Settings: media.Settings{MaxConcurrency: 3},
		Client:   fc,
	}
	mr := &media.MediaResult{
		Platform: media.PlatformInstagram,
		Items: []media.MediaItem{
			{URL: "https://cdn/1.jpg", Filename: "1.jpg"},
			{URL: "https://cdn/2.jpg", Filename: "2.jpg"},
			{URL: "https://cdn/3.jpg", Filename: "3.jpg"},
			{URL: "https://cdn/4.jpg", Filename: "4.jpg"},
		},
	}

	var lastDone atomic.Int64
	err := eng.Download(context.Background(), mr, t.TempDir(), func(done, _ int64) {
		lastDone.Store(done)
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if fc.maxInFlight.Load() < 2 {
		t.Fatalf("expected concurrent downloads, max in-flight was %d", fc.maxInFlight.Load())
	}
	if fc.maxInFlight.Load() > 3 {
		t.Fatalf("exceeded MaxConcurrency=3, max in-flight was %d", fc.maxInFlight.Load())
	}
	for i, item := range mr.Items {
		if item.SizeBytes != 100 || item.LocalPath == "" {
			t.Fatalf("item %d not populated: %+v", i, item)
		}
	}
}
