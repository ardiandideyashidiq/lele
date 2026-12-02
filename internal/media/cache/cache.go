package cache

import (
	"sync"
	"time"

	"github.com/ardiandideyashidiq/ikan-kod/internal/media"
)

type entry struct {
	result    *media.MediaResult
	expiresAt time.Time
}

// LinkCache is a thread-safe in-memory TTL cache for resolved media metadata.
type LinkCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]entry
}

// NewLinkCache creates a LinkCache with the given TTL.
func NewLinkCache(ttl time.Duration) *LinkCache {
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &LinkCache{
		ttl:     ttl,
		entries: make(map[string]entry),
	}
}

// Get returns a cached MediaResult if present and unexpired.
func (c *LinkCache) Get(key string) (*media.MediaResult, bool) {
	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expiresAt) {
		return nil, false
	}
	cp := *e.result
	cp.FromCache = true
	return &cp, true
}

// Set stores a MediaResult in the cache, pruning expired entries when the map
// grows past 256 items to bound long-running memory on 2 GB RAM VPS deployments.
func (c *LinkCache) Set(key string, res *media.MediaResult) {
	if res == nil {
		return
	}
	now := time.Now()
	cp := *res
	c.mu.Lock()
	if len(c.entries) >= 256 {
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
	}
	c.entries[key] = entry{
		result:    &cp,
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
}
