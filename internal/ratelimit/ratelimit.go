// Package ratelimit provides a FIFO token-bucket rate limiter with
// coordinated backoff (Pause/PauseUntil) for LLM API calls.
package ratelimit

import (
	"context"
	"slices"
	"sync"
	"time"
)

type waiter struct {
	ch chan struct{}
}

// Limiter is a FIFO token-bucket rate limiter.
// Concurrent callers queue in arrival order; only the head waiter sleeps on
// the refill/pause timer and deducts a token upon release. Cancelled waiters
// hand the baton to the next waiter without consuming a token, and
// Pause/PauseUntil staggers queued callers at the configured rate once the
// pause expires rather than releasing them in a burst.
//
// The zero value and a Limiter with unlimited=true impose no steady-state RPM
// cap, though Pause/PauseUntil still coordinate 429 backoff on non-nil
// limiters.
type Limiter struct {
	unlimited   bool
	mu          sync.Mutex
	rate        float64 // tokens per nanosecond
	burst       float64 // bucket capacity
	avail       float64 // current token count
	last        time.Time
	pausedUntil time.Time
	waiters     []*waiter
}

// New creates a Limiter capped at rpm requests per minute. An initial burst
// of up to 10 tokens is pre-loaded so the first requests proceed immediately.
// When rpm <= 0 an unlimited Limiter is returned (no RPM cap, though Pause
// still coordinates 429 backoff).
func New(rpm int) *Limiter {
	if rpm <= 0 {
		return &Limiter{unlimited: true}
	}
	burst := float64(rpm)
	if burst > 10 {
		burst = 10
	}
	return &Limiter{
		rate:  float64(rpm) / float64(time.Minute),
		burst: burst,
		avail: burst,
		last:  time.Now(),
	}
}

// Pause delays all callers of Wait for at least d from now. Safe on nil.
func (l *Limiter) Pause(d time.Duration) {
	if l == nil || d <= 0 {
		return
	}
	l.PauseUntil(time.Now().Add(d))
}

// PauseUntil delays all callers of Wait until at least until. If a later pause
// deadline is already active, it is preserved. To avoid bursting immediately
// after a 429 pause, available burst tokens are capped at 1 while paused.
// Safe on nil.
func (l *Limiter) PauseUntil(until time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	now := time.Now()
	if until.After(now) && until.After(l.pausedUntil) {
		if !l.unlimited && l.rate > 0 {
			if !now.Before(l.pausedUntil) {
				l.refillLocked(now)
			}
			l.last = until
			if l.avail > 1.0 {
				l.avail = 1.0
			}
		}
		l.pausedUntil = until
	}
	l.mu.Unlock()
}

// Wait blocks until any active pause expires and a token is available in FIFO
// order, or until ctx is cancelled. A nil Limiter returns immediately.
func (l *Limiter) Wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	hasRate := !l.unlimited && l.rate > 0

	l.mu.Lock()
	now := time.Now()
	if len(l.waiters) == 0 && !now.Before(l.pausedUntil) {
		if !hasRate {
			l.mu.Unlock()
			return nil
		}
		l.refillLocked(now)
		if l.avail >= 1.0 {
			l.avail -= 1.0
			l.mu.Unlock()
			return nil
		}
	}

	w := &waiter{ch: make(chan struct{})}
	l.waiters = append(l.waiters, w)
	isHead := len(l.waiters) == 1
	l.mu.Unlock()

	if !isHead {
		select {
		case <-w.ch:
			// Promoted to head of queue.
		case <-ctx.Done():
			l.cancelWaiter(w)
			return ctx.Err()
		}
	}

	// Head-of-queue loop: only this goroutine waits on the refill/pause timer
	// and deducts a token when ready, then wakes the next queued waiter.
	for {
		if err := ctx.Err(); err != nil {
			l.releaseHead(w)
			return err
		}

		l.mu.Lock()
		now := time.Now()
		var wait time.Duration
		if now.Before(l.pausedUntil) {
			wait = l.pausedUntil.Sub(now)
		} else if !hasRate {
			l.popHeadLocked(w)
			l.mu.Unlock()
			return nil
		} else {
			l.refillLocked(now)
			if l.avail >= 1.0 {
				l.avail -= 1.0
				l.popHeadLocked(w)
				l.mu.Unlock()
				return nil
			}
			need := (1.0 - l.avail) / l.rate
			if need < float64(time.Millisecond) {
				need = float64(time.Millisecond)
			}
			wait = time.Duration(need)
		}
		l.mu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			l.releaseHead(w)
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (l *Limiter) refillLocked(now time.Time) {
	if elapsed := now.Sub(l.last); elapsed > 0 {
		l.avail += float64(elapsed) * l.rate
		if l.avail > l.burst {
			l.avail = l.burst
		}
		l.last = now
	}
}

func (l *Limiter) popHeadLocked(w *waiter) {
	if len(l.waiters) > 0 && l.waiters[0] == w {
		l.waiters = l.waiters[1:]
		if len(l.waiters) > 0 {
			close(l.waiters[0].ch)
		}
	}
}

func (l *Limiter) releaseHead(w *waiter) {
	l.mu.Lock()
	l.popHeadLocked(w)
	l.mu.Unlock()
}

func (l *Limiter) cancelWaiter(w *waiter) {
	l.mu.Lock()
	idx := slices.Index(l.waiters, w)
	if idx == 0 {
		// Promoted concurrently with ctx.Done(); pass the baton to the next waiter.
		l.popHeadLocked(w)
	} else if idx > 0 {
		l.waiters = slices.Delete(l.waiters, idx, idx+1)
	}
	l.mu.Unlock()
}
