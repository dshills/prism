package reports

import (
	"context"
	"sync"
	"time"
)

// loadTimeout bounds a load, which no longer ends when its caller gives up.
const loadTimeout = 2 * time.Minute

// memo keeps values for a while and loads each missing key once, however
// many callers ask for it at the same time.
type memo[K comparable, V any] struct {
	ttl time.Duration
	max int
	now func() time.Time

	mu       sync.Mutex
	entries  map[K]memoEntry[V]
	inflight map[K]*call[V]
}

type memoEntry[V any] struct {
	val     V
	expires time.Time
}

// call is a load in progress; done is closed once val and err are set.
type call[V any] struct {
	done chan struct{}
	val  V
	err  error
}

func newMemo[K comparable, V any](ttl time.Duration, maxEntries int) *memo[K, V] {
	return &memo[K, V]{
		ttl:      ttl,
		max:      max(maxEntries, 1),
		now:      time.Now,
		entries:  make(map[K]memoEntry[V]),
		inflight: make(map[K]*call[V]),
	}
}

// Do returns the value kept for key, or loads it. Callers asking for a key
// that is being loaded wait for that load. A failed load is not kept.
func (m *memo[K, V]) Do(ctx context.Context, key K, load func(context.Context) (V, error)) (V, error) {
	m.mu.Lock()
	if e, ok := m.entries[key]; ok && m.now().Before(e.expires) {
		m.mu.Unlock()
		return e.val, nil
	}
	if c, ok := m.inflight[key]; ok {
		m.mu.Unlock()
		return c.wait(ctx)
	}
	c := &call[V]{done: make(chan struct{})}
	m.inflight[key] = c
	m.mu.Unlock()

	go func() {
		// The load does not end with the caller that started it: others
		// may be waiting for it.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		val, err := load(lctx)

		m.mu.Lock()
		delete(m.inflight, key)
		if err == nil {
			m.store(key, val)
		}
		m.mu.Unlock()

		c.val, c.err = val, err
		close(c.done)
	}()
	return c.wait(ctx)
}

// Forget drops the value kept for key.
func (m *memo[K, V]) Forget(key K) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, key)
}

// store keeps val for key. When the memo is full it first drops expired
// entries and then, if it is still full, the entry closest to expiring.
// m.mu must be held.
func (m *memo[K, V]) store(key K, val V) {
	now := m.now()
	if _, ok := m.entries[key]; !ok && len(m.entries) >= m.max {
		var (
			soonest   K
			soonestAt time.Time
			found     bool
		)
		for k, e := range m.entries {
			if !now.Before(e.expires) {
				delete(m.entries, k)
				continue
			}
			if !found || e.expires.Before(soonestAt) {
				soonest, soonestAt, found = k, e.expires, true
			}
		}
		if found && len(m.entries) >= m.max {
			delete(m.entries, soonest)
		}
	}
	m.entries[key] = memoEntry[V]{val: val, expires: now.Add(m.ttl)}
}

func (c *call[V]) wait(ctx context.Context) (V, error) {
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	}
}
