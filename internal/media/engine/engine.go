package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/auth"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/cache"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/registry"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/resolvers"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/transport"
	"github.com/ardiandideyashidiq/ikan-kod/internal/media/vault"
)

// Engine coordinates transport, cookies, cache, and platform resolvers.
type Engine struct {
	Settings media.Settings
	Client   transport.Client
	Cookies  *auth.Store
	Cache    *cache.LinkCache
	Registry *registry.Registry
}

// New constructs an Engine from Settings, loading cookies from disk or vault.
func New(cfg media.Settings) (*Engine, error) {
	store := auth.NewStore()
	if err := store.LoadDir(cfg.CookieDir); err != nil {
		return nil, fmt.Errorf("load cookie dir: %w", err)
	}
	if pw := os.Getenv("SOSMED_VAULT_PASSWORD"); pw != "" && cfg.CookieVault != "" {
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
func (e *Engine) Resolve(ctx context.Context, rawURL string) (*media.MediaResult, error) {
	if e.Settings.CacheEnabled {
		if hit, ok := e.Cache.Get(rawURL); ok {
			return hit, nil
		}
	}

	rctx := &registry.ResolveContext{
		Client:   e.Client,
		Cookies:  e.Cookies,
		Settings: e.Settings,
	}
	res, err := e.Registry.Resolve(ctx, rctx, rawURL)
	if err != nil {
		return nil, err
	}
	if e.Settings.CacheEnabled {
		e.Cache.Set(rawURL, res)
	}
	return res, nil
}

// Download streams all items in res into outDir (or e.Settings.OutDir if empty).
func (e *Engine) Download(ctx context.Context, res *media.MediaResult, outDir string, onProgress transport.ProgressFunc) error {
	if outDir == "" {
		outDir = e.Settings.OutDir
	}
	for i := range res.Items {
		item := &res.Items[i]
		name := item.Filename
		if name == "" {
			name = fmt.Sprintf("%s_%d.bin", res.Platform, i)
		}
		dst := filepath.Join(outDir, name)
		n, err := e.Client.DownloadToFile(ctx, item.URL, item.Headers, dst, e.Settings.MaxBytes, onProgress)
		if err != nil {
			return err
		}
		item.LocalPath = dst
		item.SizeBytes = n
	}
	return nil
}

// Close releases pooled HTTP connections.
func (e *Engine) Close() error {
	if e.Client != nil {
		return e.Client.Close()
	}
	return nil
}
