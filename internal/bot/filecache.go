package bot

import (
	"sync"
	"time"

	"github.com/ardiandideyashidiq/lele/internal/media"
)

type cachedFileID struct {
	kind   media.MediaKind
	fileID string
}

type cachedMedia struct {
	caption   string
	items     []cachedFileID
	expiresAt time.Time
}

// fileIDCache is a bounded, thread-safe in-memory TTL cache of Telegram file_ids
// keyed by source URL. Cache hits skip resolve, CDN download, and Telegram upload.
type fileIDCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]cachedMedia
}

func newFileIDCache(ttl time.Duration) *fileIDCache {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &fileIDCache{
		ttl:     ttl,
		entries: make(map[string]cachedMedia),
	}
}

func (c *fileIDCache) Get(rawURL string) (cachedMedia, bool) {
	if c == nil {
		return cachedMedia{}, false
	}
	c.mu.RLock()
	e, ok := c.entries[rawURL]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expiresAt) {
		return cachedMedia{}, false
	}
	return e, true
}

func (c *fileIDCache) Set(rawURL, caption string, items []cachedFileID) {
	if c == nil || len(items) == 0 {
		return
	}
	now := time.Now()
	c.mu.Lock()
	if len(c.entries) >= 512 {
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		// If still full after pruning expired entries, drop an arbitrary entry
		// to keep memory bounded on low-RAM VPS deployments.
		if len(c.entries) >= 512 {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	c.entries[rawURL] = cachedMedia{
		caption:   caption,
		items:     items,
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
}

func (c *fileIDCache) Delete(rawURL string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, rawURL)
	c.mu.Unlock()
}
