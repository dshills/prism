package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxRetryAfter caps how long a server may ask us to wait before a retry. A
// longer Retry-After fails at once: the review would stall past any useful
// point, and the caller is better served by the error.
const maxRetryAfter = 60 * time.Second

type rateLimitError struct {
	// retryAfter is the wait the server asked for (0 when it gave none).
	retryAfter time.Duration
	body       string
}

func (e *rateLimitError) Error() string {
	msg := "rate limited"
	if e.retryAfter > 0 {
		msg = fmt.Sprintf("rate limited (retry after %s)", e.retryAfter)
	}
	if e.body != "" {
		return msg + ": " + e.body
	}
	return msg
}

type serverError struct {
	statusCode int
	body       string
	// retryAfter is the wait the server asked for (0 when it gave none).
	retryAfter time.Duration
}

func (e *serverError) Error() string {
	return "server error: " + e.body
}

type authError struct {
	message string
}

func (e *authError) Error() string {
	return "authentication error: " + e.message
}

// IsAuthError checks if an error is, or wraps, an authentication error.
func IsAuthError(err error) bool {
	var ae *authError
	return errors.As(err, &ae)
}

// newRateLimitError is the error for a 429 response with header h and optional body.
func newRateLimitError(h http.Header, body string) *rateLimitError {
	return &rateLimitError{
		retryAfter: parseRetryAfter(h, time.Now()),
		body:       trimSnippet(body, maxRateLimitBodySnippet),
	}
}

type rateLimitHookKey struct{}

// WithRateLimitHook attaches a callback to ctx that is invoked whenever any
// provider receives an HTTP 429 response with the suggested pause duration.
// Callers can wire this to ratelimit.Limiter.Pause so concurrent workers pause
// together instead of hammering a rate-limited endpoint.
func WithRateLimitHook(ctx context.Context, fn func(time.Duration)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, rateLimitHookKey{}, fn)
}

func notifyRateLimit(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	if fn, ok := ctx.Value(rateLimitHookKey{}).(func(time.Duration)); ok && fn != nil {
		fn(d)
	}
}

// newServerError is the error for a 5xx or 408 response with header h and body.
func newServerError(status int, h http.Header, body string) *serverError {
	return &serverError{statusCode: status, body: body, retryAfter: parseRetryAfter(h, time.Now())}
}

// parseRetryAfter reads how long the server asked us to wait: retry-after-ms
// (milliseconds, sent by OpenAI and Anthropic) or Retry-After (seconds, or an
// HTTP date). It returns 0 when neither is present or usable, including a
// date already past.
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	if v := strings.TrimSpace(h.Get("Retry-After-Ms")); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil && ms > 0 {
			return time.Duration(ms * float64(time.Millisecond))
		}
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		if secs > 0 {
			return time.Duration(secs * float64(time.Second))
		}
		return 0
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func isRetryable(err error) bool {
	switch err.(type) {
	case *rateLimitError:
		return true
	case *serverError:
		return true
	case *brokenResponse:
		return true
	default:
		return droppedConnection(err)
	}
}

// droppedConnection reports whether err is a connection that dropped
// mid-request: reset or closed by the server, or an HTTP/2 connection it
// sent away. One such drop fails every request on the connection at once,
// and asking again on a new one usually works. The request may already have
// reached the model, and been billed, but its answer is lost either way.
// Timeouts and cancellations are not drops: the review already waited as
// long as it would, and asking again would only wait as long again. Nor is a
// connection that was never made (a local server that isn't running).
func droppedConnection(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	// net/http's bundled HTTP/2 errors are unexported; their text is stable.
	msg := err.Error()
	return strings.Contains(msg, "http2: server sent GOAWAY") || strings.Contains(msg, "http2: client connection lost")
}

// retryDelay is how long to wait before retry number attempt+1 after err. A
// wait the server asked for is used as given, with a little jitter so
// concurrent chunks told the same thing do not all return at once. Otherwise
// the backoff doubles from 1s, and starts at 2s for a rate limit, which needs
// time to refill rather than a quick second try. ok is false when the server
// asked for longer than maxRetryAfter.
func retryDelay(attempt int, err error) (d time.Duration, ok bool) {
	var asked time.Duration
	switch e := err.(type) {
	case *rateLimitError:
		asked = e.retryAfter
	case *serverError:
		asked = e.retryAfter
	}
	if asked > maxRetryAfter {
		return 0, false
	}
	if asked > 0 {
		return asked + time.Duration(float64(asked)*0.25*rand.Float64()), true
	}

	base := time.Duration(1<<uint(attempt)) * time.Second
	if _, limited := err.(*rateLimitError); limited {
		base *= 2
	}
	// Add jitter: 50-150% of base to avoid thundering herd
	return time.Duration(float64(base) * (0.5 + rand.Float64())), true
}

// sleep waits for d or until ctx is done. Tests replace it to skip the wait.
var sleep = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func retryWithBackoff(ctx context.Context, maxRetries int, fn func() error) error {
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		lastErr = fn()
		if lastErr == nil {
			return nil
		}

		// Don't retry auth errors
		if _, ok := lastErr.(*authError); ok {
			return lastErr
		}

		// Only retry retryable errors (rate limit, server errors, dropped
		// connections)
		if !isRetryable(lastErr) {
			return lastErr
		}

		if attempt < maxRetries {
			d, ok := retryDelay(attempt, lastErr)
			if !ok {
				return lastErr
			}
			if err := sleep(ctx, d); err != nil {
				return err
			}
		}
	}
	return lastErr
}

// brokenResponse is a success (200) whose answer can't be used: a body that
// isn't the API's JSON, or no answer in it from a model that finished
// normally. It is a glitch on the way back, like a dropped connection, and
// asked again. An answer a content filter withheld is not one: asking again
// would be withheld again.
type brokenResponse struct {
	msg string
	err error
}

func (e *brokenResponse) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

func (e *brokenResponse) Unwrap() error { return e.err }

// spent sums what every attempt at one request cost, since an answer that
// is asked again was billed too.
type spent struct {
	usage Usage
	calls int
}

// answered records an attempt the model answered, with its usage.
func (s *spent) answered(u Usage) {
	s.usage.Add(u)
	s.calls++
}

// unread records an attempt the model answered in a body that couldn't be
// read: it was billed, for an amount not known.
func (s *spent) unread() {
	s.usage.CostMissing = true
	s.calls++
}

// lost records an attempt that failed before any answer (dropped, timed
// out, cancelled) with err. Unless its connection was never made, it may
// have reached the model and been billed, or not, so its cost is not known;
// it is not counted as a call.
func (s *spent) lost(err error) {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return
	}
	s.usage.CostMissing = true
}

// into puts the sum in resp, once any attempt may have reached the model.
func (s spent) into(resp *ReviewResponse) {
	if s.calls == 0 && !s.usage.CostMissing {
		return
	}
	resp.Usage = s.usage
	if s.calls > 1 {
		resp.Calls = s.calls
		resp.TokensUsed = s.usage.InputTokens + s.usage.OutputTokens
	}
}

// truncatedError is a response cut off at its output limit. Its content is
// incomplete, so it is never parsed; the caller reviews smaller parts or asks
// for a larger limit instead. On reasoning models the limit also covers the
// hidden reasoning, so the cut can come before any visible output.
type truncatedError struct {
	maxTokens int
}

func (e *truncatedError) Error() string {
	return fmt.Sprintf("response cut off at the output limit (%d tokens)", e.maxTokens)
}

// IsTruncated reports whether err is, or wraps, a response cut off at its
// output limit.
func IsTruncated(err error) bool {
	var te *truncatedError
	return errors.As(err, &te)
}
