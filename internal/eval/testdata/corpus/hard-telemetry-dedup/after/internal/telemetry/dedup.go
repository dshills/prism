package telemetry

import (
	"sync"
	"time"
)

// window remembers the readings it has let through for ttl, so that a
// reading delivered twice in that time is stored once.
type window struct {
	ttl time.Duration

	mu        sync.Mutex
	seen      map[readingKey]time.Time
	lastSweep time.Time
}

// readingKey identifies a reading: a device takes one measurement of a
// metric at a time.
type readingKey struct {
	device string
	metric string
	at     time.Time
}

func keyOf(r Reading) readingKey {
	return readingKey{device: r.DeviceID, metric: r.Metric, at: r.At}
}

func newWindow(ttl time.Duration) *window {
	return &window{ttl: ttl, seen: make(map[readingKey]time.Time)}
}

// claim returns the readings not seen in the window, and marks them seen.
// A reading repeated within rs is returned once.
func (w *window) claim(rs []Reading, now time.Time) []Reading {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sweep(now)
	var fresh []Reading
	for _, r := range rs {
		k := keyOf(r)
		if _, ok := w.seen[k]; ok {
			continue
		}
		w.seen[k] = now
		fresh = append(fresh, r)
	}
	return fresh
}

// release forgets readings claimed but not stored.
func (w *window) release(rs []Reading) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range rs {
		delete(w.seen, keyOf(r))
	}
}

// sweep drops what was seen longer ago than ttl. It walks the whole map, so
// it runs at most every ttl/16. w.mu must be held.
func (w *window) sweep(now time.Time) {
	if now.Sub(w.lastSweep) < w.ttl/16 {
		return
	}
	for k, at := range w.seen {
		if now.Sub(at) > w.ttl {
			delete(w.seen, k)
		}
	}
	w.lastSweep = now
}
