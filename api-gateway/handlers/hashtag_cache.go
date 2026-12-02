package handlers

import (
	"sync"
	"time"
)

// hashtagCacheMaxEntries bounds process memory. Hashtag counts
// are cheap to recompute, so when the cache is full we drop
// expired entries and, if that is not enough, reset it. A hard
// cap is what keeps a per-viewer key from growing without bound
// in a long-lived gateway.
const hashtagCacheMaxEntries = 4096

// hashtagCache is a tiny process-local TTL cache for the
// count and trending reads. It is deliberately dependency-free:
// the only Redis client in the process is Asynq's, and a
// hashtag count is cheap to recompute. A missing cache (nil)
// simply means "always query".
//
// The cache stores interface{} because the two call sites use
// different value types; the handler type-asserts on read and
// falls through to the database on a mismatch.
type hashtagCache struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]hashtagCacheEntry
}

type hashtagCacheEntry struct {
	value     any
	expiresAt time.Time
}

func newHashtagCache() *hashtagCache {
	return &hashtagCache{
		now:     time.Now,
		entries: make(map[string]hashtagCacheEntry),
	}
}

func (c *hashtagCache) get(key string) (any, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !entry.expiresAt.IsZero() && !c.now().Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	return entry.value, true
}

func (c *hashtagCache) set(key string, value any, ttl time.Duration) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= hashtagCacheMaxEntries {
		now := c.now()
		for k, e := range c.entries {
			if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= hashtagCacheMaxEntries {
			c.entries = make(map[string]hashtagCacheEntry, hashtagCacheMaxEntries)
		}
	}
	entry := hashtagCacheEntry{value: value}
	if ttl > 0 {
		entry.expiresAt = c.now().Add(ttl)
	}
	c.entries[key] = entry
}
