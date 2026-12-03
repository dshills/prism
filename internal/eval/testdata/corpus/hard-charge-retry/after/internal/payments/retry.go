package payments

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// StatusError is a response with an unexpected status.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("processor: %d %s: %s", e.Code, http.StatusText(e.Code), e.Body)
}

// transportError is a request that got no response: refused, reset or
// timed out. The processor may or may not have seen it.
type transportError struct{ err error }

func (e *transportError) Error() string { return e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// retryable reports whether an attempt that failed with err is worth
// repeating.
func retryable(err error) bool {
	var te *transportError
	if errors.As(err, &te) {
		return true
	}
	var se *StatusError
	if errors.As(err, &se) {
		switch {
		case se.Code == http.StatusTooManyRequests:
			return true
		case se.Code == http.StatusConflict:
			// The processor is still working on an earlier attempt with
			// this idempotency key.
			return true
		case se.Code >= 500:
			return true
		}
	}
	return false
}

// backoff is how long to wait before the attempt after attempt: the
// processor's Retry-After if it sent one, otherwise a random wait of up to
// baseBackoff doubled for each attempt so far, capped at maxBackoff.
func (c *Client) backoff(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return min(retryAfter, c.maxBackoff)
	}
	ceiling := c.maxBackoff
	if attempt < 30 {
		ceiling = min(c.baseBackoff<<(attempt-1), c.maxBackoff)
	}
	return time.Duration(rand.Int64N(int64(ceiling))) + time.Millisecond
}

// parseRetryAfter reads a Retry-After header in seconds or as an HTTP date.
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
