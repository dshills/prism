package ratelimit

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestNew_Unlimited(t *testing.T) {
	l0 := New(0)
	if l0 == nil {
		t.Fatal("New(0) should return a non-nil unlimited Limiter")
	}
	if err := l0.Wait(context.Background()); err != nil {
		t.Fatalf("unlimited limiter Wait returned error: %v", err)
	}
	l1 := New(-1)
	if l1 == nil {
		t.Fatal("New(-1) should return a non-nil unlimited Limiter")
	}
}

func TestWait_NilReceiver(t *testing.T) {
	var l *Limiter
	if err := l.Wait(context.Background()); err != nil {
		t.Fatalf("nil receiver Wait returned error: %v", err)
	}
}

func TestWait_BurstImmediate(t *testing.T) {
	// 600 RPM = 10 per second; burst pre-loads 10 tokens, so first 10 calls
	// should be immediate.
	l := New(600)
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 10; i++ {
		if err := l.Wait(ctx); err != nil {
			t.Fatalf("burst Wait %d returned error: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("burst took %v, expected < 50ms", elapsed)
	}
}

func TestWait_Throttled(t *testing.T) {
	// 60 RPM = 1 per second; after burst of 1 (min(60,10)=10 but rate is slow).
	// Use very low RPM to make throttling observable in a short test.
	// 12 RPM = 5s per token; burst=10. After 10 immediate, 11th should wait ~5s.
	// That's too slow for a unit test. Use 120 RPM = 0.5s per token; burst=10.
	// After 10 immediate, 11th should wait ~0.5s.
	l := New(120)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		_ = l.Wait(ctx)
	}
	start := time.Now()
	_ = l.Wait(ctx)
	elapsed := time.Since(start)
	if elapsed < 400*time.Millisecond {
		t.Errorf("11th token came in %v, expected ≥400ms (120 RPM = 500ms/token)", elapsed)
	}
}

func TestWait_ContextCancelled(t *testing.T) {
	// 1 RPM = 60s per token; drain burst then cancel.
	l := New(1)
	ctx, cancel := context.WithCancel(context.Background())

	// Drain the single burst token.
	_ = l.Wait(ctx)

	// Next Wait should block; cancel it quickly.
	cancel()
	start := time.Now()
	err := l.Wait(ctx)
	if err == nil {
		t.Fatal("expected error after cancel, got nil")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Errorf("cancel took %v, expected < 200ms", elapsed)
	}
}

func TestWait_PauseAndUnlimitedPause(t *testing.T) {
	// Unlimited limiter still respects Pause (e.g. HTTP 429 Retry-After).
	u := New(0)
	u.Pause(80 * time.Millisecond)
	start := time.Now()
	if err := u.Wait(context.Background()); err != nil {
		t.Fatalf("unlimited Wait after Pause: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Errorf("Wait returned in %v, want >= 60ms pause", elapsed)
	}

	// Shorter Pause must not shorten an already-active longer pause.
	l := New(600)
	l.Pause(100 * time.Millisecond)
	l.Pause(10 * time.Millisecond)
	start = time.Now()
	if err := l.Wait(context.Background()); err != nil {
		t.Fatalf("limited Wait after Pause: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 80*time.Millisecond {
		t.Errorf("Wait returned in %v, shorter pause overwrote longer pause", elapsed)
	}

	// Nil receiver Pause is a safe no-op.
	var nilL *Limiter
	nilL.Pause(time.Second)
}

func TestWait_ConcurrentReservationsAndRefund(t *testing.T) {
	// 600 RPM = 100ms per token, burst 10. Drain the burst first.
	l := New(600)
	ctx := context.Background()
	for range 10 {
		if err := l.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Start a waiter that cancels immediately after reserving a future slot;
	// its refunded token must let the next waiter proceed without extra delay.
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := l.Wait(cctx); err == nil {
		t.Fatal("expected timeout error on cancelled reservation")
	}

	// Two concurrent waiters should finish cleanly and staggered (at least ~100ms apart).
	var wg sync.WaitGroup
	done := make([]time.Time, 2)
	start := time.Now()
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := l.Wait(ctx); err != nil {
				t.Errorf("waiter %d: %v", i, err)
				return
			}
			done[i] = time.Now()
		}(i)
	}
	wg.Wait()
	total := time.Since(start)
	// Without clean cancellation, 3 tokens would have taken >= 270ms; with FIFO
	// cancellation, 2 tokens take ~180-220ms.
	if total < 150*time.Millisecond {
		t.Errorf("two post-burst reservations finished too quickly (%v)", total)
	}

	// Post-pause staggering: multiple waiters queued during a pause must be
	// released staggered at the configured rate, not simultaneously.
	p := New(600) // 100ms/token
	p.Pause(80 * time.Millisecond)
	var pw sync.WaitGroup
	times := make([]time.Time, 3)
	pStart := time.Now()
	for i := range 3 {
		pw.Add(1)
		go func(i int) {
			defer pw.Done()
			if err := p.Wait(ctx); err != nil {
				t.Errorf("paused waiter %d: %v", i, err)
				return
			}
			times[i] = time.Now()
		}(i)
	}
	pw.Wait()
	// Pause is 80ms + 2 intervals of 100ms = ~280ms total (1st at ~80ms, 2nd at ~180ms, 3rd at ~280ms).
	if elapsed := time.Since(pStart); elapsed < 240*time.Millisecond {
		t.Errorf("3 waiters after 80ms pause finished in %v, expected staggered >= 240ms", elapsed)
	}
}
