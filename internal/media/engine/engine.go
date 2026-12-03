package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/ardiandideyashidiq/lele/internal/media"
	"github.com/ardiandideyashidiq/lele/internal/media/auth"
	"github.com/ardiandideyashidiq/lele/internal/media/cache"
	"github.com/ardiandideyashidiq/lele/internal/media/registry"
	"github.com/ardiandideyashidiq/lele/internal/media/resolvers"
	"github.com/ardiandideyashidiq/lele/internal/media/transport"
	"github.com/ardiandideyashidiq/lele/internal/media/vault"
)

type resolveCall struct {
	done chan struct{}
	res  *media.MediaResult
	err  error
}

// Engine coordinates transport, cookies, cache, and platform resolvers.
type Engine struct {
	Settings media.Settings
	Client   transport.Client
	Cookies  *auth.Store
	Cache    *cache.LinkCache
	Registry *registry.Registry

	sfMu    sync.Mutex
	sfCalls map[string]*resolveCall
}

// New constructs an Engine from Settings, loading cookies from disk or vault.
func New(cfg media.Settings) (*Engine, error) {
	store := auth.NewStore()
	if err := store.LoadDir(cfg.CookieDir); err != nil {
		return nil, fmt.Errorf("load cookie dir: %w", err)
	}
	if pw := os.Getenv("LELE_VAULT_PASSWORD"); pw != "" && cfg.CookieVault != "" {
		if _, err := os.Stat(cfg.CookieVault); err == nil {
			files, err := vault.UnlockToMemory(cfg.CookieVault, pw)
			if err != nil {
				return nil, fmt.Errorf("unlock cookie vault: %w", err)
			}
			store.LoadMemory(files)
		}
	}

	return &Engine{
		Settings: cfg,
		Client:   transport.NewDualClient(cfg),
		Cookies:  store,
		Cache:    cache.NewLinkCache(cfg.LinkCacheTTL),
		Registry: registry.New(resolvers.All(), cfg.AllowThirdParty),
	}, nil
}

// Resolve resolves a URL into downloadable MediaItems (using cache if enabled).
// Concurrent calls for the same URL are coalesced (singleflight) so upstream
// resolvers only run once per in-flight URL.
func (e *Engine) Resolve(ctx context.Context, rawURL string) (*media.MediaResult, error) {
	if e.Settings.CacheEnabled {
		if hit, ok := e.Cache.Get(rawURL); ok {
			return hit, nil
		}
	}

	e.sfMu.Lock()
	if e.sfCalls == nil {
		e.sfCalls = make(map[string]*resolveCall)
	}
	if call, ok := e.sfCalls[rawURL]; ok {
		e.sfMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return nil, call.err
			}
			cp := *call.res
			return &cp, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &resolveCall{done: make(chan struct{})}
	e.sfCalls[rawURL] = call
	e.sfMu.Unlock()

	defer func() {
		e.sfMu.Lock()
		delete(e.sfCalls, rawURL)
		e.sfMu.Unlock()
		close(call.done)
	}()

	rctx := &registry.ResolveContext{
		Client:   e.Client,
		Cookies:  e.Cookies,
		Settings: e.Settings,
	}
	res, err := e.Registry.Resolve(ctx, rctx, rawURL)
	call.res = res
	call.err = err
	if err != nil {
		return nil, err
	}
	if e.Settings.CacheEnabled {
		e.Cache.Set(rawURL, res)
	}
	cp := *res
	return &cp, nil
}

// Download streams all items in res into outDir (or e.Settings.OutDir if empty).
// Multi-item results (carousels/albums) are downloaded concurrently, bounded by
// Settings.MaxConcurrency.
func (e *Engine) Download(ctx context.Context, res *media.MediaResult, outDir string, onProgress transport.ProgressFunc) error {
	if outDir == "" {
		outDir = e.Settings.OutDir
	}
	if len(res.Items) == 0 {
		return nil
	}
	if len(res.Items) == 1 {
		item := &res.Items[0]
		name := item.Filename
		if name == "" {
			name = fmt.Sprintf("%s_0.bin", res.Platform)
		}
		dst := filepath.Join(outDir, name)
		n, err := e.Client.DownloadToFile(ctx, item.URL, item.Headers, dst, e.Settings.MaxBytes, onProgress)
		if err != nil {
			return err
		}
		item.LocalPath = dst
		item.SizeBytes = n
		return nil
	}

	limit := e.Settings.MaxConcurrency
	if limit <= 0 {
		limit = 3
	}
	if limit > len(res.Items) {
		limit = len(res.Items)
	}

	dlCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var errOnce sync.Once
	var firstErr error

	// Track aggregate progress across concurrent items without data races.
	itemDone := make([]atomic.Int64, len(res.Items))
	itemTotal := make([]atomic.Int64, len(res.Items))

	for i := range res.Items {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-dlCtx.Done():
				return
			}

			item := &res.Items[idx]
			name := item.Filename
			if name == "" {
				name = fmt.Sprintf("%s_%d.bin", res.Platform, idx)
			}
			dst := filepath.Join(outDir, name)

			var itemProg transport.ProgressFunc
			if onProgress != nil {
				itemProg = func(done, total int64) {
					itemDone[idx].Store(done)
					if total > 0 {
						itemTotal[idx].Store(total)
					}
					var sumDone, sumTotal int64
					for j := range itemDone {
						sumDone += itemDone[j].Load()
						sumTotal += itemTotal[j].Load()
					}
					onProgress(sumDone, sumTotal)
				}
			}

			n, err := e.Client.DownloadToFile(dlCtx, item.URL, item.Headers, dst, e.Settings.MaxBytes, itemProg)
			if err != nil {
				errOnce.Do(func() {
					firstErr = err
					cancel()
				})
				return
			}
			item.LocalPath = dst
			item.SizeBytes = n
		}(i)
	}

	wg.Wait()
	return firstErr
}

// Close releases pooled HTTP connections.
func (e *Engine) Close() error {
	if e.Client != nil {
		return e.Client.Close()
	}
	return nil
}
