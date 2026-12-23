// Package ttlcache keeps outside services' answers for the sidecars until
// they expire: bounded, one fetch for concurrent misses, errors never kept.
package ttlcache

import (
	"context"
	"sync"
	"time"
)

// Cache keeps provider answers by key until their expiry and folds concurrent
// misses on one key into one fetch: every loom user asking the same shares the
// one request. Errors are never kept: the next call asks again.
type Cache[V any] struct {
	mu       sync.Mutex
	entries  map[string]entry[V]
	inflight map[string]*call[V]
	now      func() time.Time
	// limit bounds the entries; past it the expired go, then the one closest
	// to expiring.
	limit int
}

type entry[V any] struct {
	value   V
	expires time.Time
}

type call[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// New returns a cache of at most limit entries on the clock now.
func New[V any](now func() time.Time, limit int) *Cache[V] {
	return &Cache[V]{entries: map[string]entry[V]{}, inflight: map[string]*call[V]{}, now: now, limit: limit}
}

// Peek returns the kept value for key while it is current, without fetching.
func (c *Cache[V]) Peek(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && c.now().Before(e.expires) {
		return e.value, true
	}
	var zero V
	return zero, false
}

// Get returns the kept value for key, else fetches it once for every caller
// waiting on key and keeps it until expires(now). The fetch runs detached
// from any one caller, so a caller that gives up does not fail the others.
func (c *Cache[V]) Get(ctx context.Context, key string, expires func(time.Time) time.Time, fetch func(context.Context) (V, error)) (V, error) {
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && c.now().Before(e.expires) {
		c.mu.Unlock()
		return e.value, nil
	}
	running, ok := c.inflight[key]
	if !ok {
		running = &call[V]{done: make(chan struct{})}
		c.inflight[key] = running
		go c.run(context.WithoutCancel(ctx), key, running, expires, fetch)
	}
	c.mu.Unlock()
	select {
	case <-running.done:
		return running.value, running.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}

func (c *Cache[V]) run(ctx context.Context, key string, running *call[V], expires func(time.Time) time.Time, fetch func(context.Context) (V, error)) {
	running.value, running.err = fetch(ctx)
	c.mu.Lock()
	delete(c.inflight, key)
	if running.err == nil {
		c.prune(key)
		c.entries[key] = entry[V]{value: running.value, expires: expires(c.now())}
	}
	c.mu.Unlock()
	close(running.done)
}

// prune makes room for key; the caller holds mu. At the limit the expired go
// first, then the entry closest to expiring: never all at once, which would
// send every user's next request to the provider together.
func (c *Cache[V]) prune(key string) {
	if _, ok := c.entries[key]; ok || len(c.entries) < c.limit {
		return
	}
	now := c.now()
	oldest, first := "", time.Time{}
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
			continue
		}
		if oldest == "" || e.expires.Before(first) {
			oldest, first = k, e.expires
		}
	}
	if len(c.entries) >= c.limit {
		delete(c.entries, oldest)
	}
}
