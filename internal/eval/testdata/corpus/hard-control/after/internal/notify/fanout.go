package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Broadcast sends payload to every subscriber at once, at most limit at a
// time, logging progress every logEvery until all are done. It returns the
// errors of the deliveries that failed, joined.
func (s *Sender) Broadcast(ctx context.Context, subs []Subscriber, payload []byte, limit int, logEvery time.Duration, log *slog.Logger) error {
	if limit <= 0 {
		limit = 8
	}
	if logEvery <= 0 {
		logEvery = 10 * time.Second
	}
	sem := make(chan struct{}, limit)
	errs := make([]error, len(subs))
	var sent atomic.Int64
	var wg sync.WaitGroup
	wg.Add(len(subs))
	for i, sub := range subs {
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = fmt.Errorf("%s: %w", sub.ID, ctx.Err())
				return
			}
			defer func() { <-sem }()
			if err := s.Send(ctx, sub, payload); err != nil {
				errs[i] = err
				return
			}
			sent.Add(1)
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	ticker := time.NewTicker(logEvery)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return errors.Join(errs...)
		case <-ticker.C:
			log.Info("broadcast running", "sent", sent.Load(), "subscribers", len(subs))
		}
	}
}
