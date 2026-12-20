package service

import (
	"strconv"
	"sync"

	"perseus/internal/model"
)

// analysisCacheEntries caps the analysis result cache. A response is tens of
// kilobytes, so the cache stays within a few tens of megabytes.
const analysisCacheEntries = 256

// resultCache holds finished analysis responses. A response is a pure function
// of a session's samples and frame rotation, and both are fixed once its
// summary is ready, so the work of loading ~50k samples is done once per
// session view rather than on every request.
type resultCache struct {
	mu  sync.Mutex
	max int
	m   map[string]any
}

func newResultCache(max int) *resultCache {
	return &resultCache{max: max, m: make(map[string]any, max)}
}

func (c *resultCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[key]
	return v, ok
}

func (c *resultCache) put(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; !ok && len(c.m) >= c.max {
		// shortcut: evicts an arbitrary entry, not the least recent; move to an
		// LRU if hit rates show it matters.
		for k := range c.m {
			delete(c.m, k)
			break
		}
	}
	c.m[key] = v
}

// cached returns the response for key, building and storing it on a miss.
//
// Only a session whose summary is ready is cached, and the key carries its
// updated_at. Every write that can change samples, distances or the rotation
// moves the summary back to pending and bumps updated_at, so an entry can never
// be served for data it was not built from. The value is shared between
// callers: handlers only serialize it, and nothing may mutate it.
func cached[T any](s *analysisService, sess *model.Session, key string, build func() (T, error)) (T, error) {
	if sess.SummaryStatus != model.SummaryStatusReady {
		return build()
	}
	full := sess.ID.String() + "|" + strconv.FormatInt(sess.UpdatedAt.UnixNano(), 10) + "|" + key
	if v, ok := s.cache.get(full); ok {
		return v.(T), nil
	}
	v, err := build()
	if err == nil {
		s.cache.put(full, v)
	}
	return v, err
}
