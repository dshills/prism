package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestMain skips real backoff waits: the tests check how often and how long
// prism would wait, not the wall clock.
func TestMain(m *testing.M) {
	sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	os.Exit(m.Run())
}

// recordSleeps records each backoff wait for the rest of the test.
func recordSleeps(t *testing.T) func() []time.Duration {
	t.Helper()
	var mu sync.Mutex
	var waits []time.Duration
	old := sleep
	sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		return ctx.Err()
	}
	t.Cleanup(func() { sleep = old })
	return func() []time.Duration {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Duration(nil), waits...)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    time.Duration
	}{
		{"none", nil, 0},
		{"seconds", map[string]string{"Retry-After": "7"}, 7 * time.Second},
		{"fractional seconds", map[string]string{"Retry-After": "1.5"}, 1500 * time.Millisecond},
		{"milliseconds win", map[string]string{"Retry-After": "7", "Retry-After-Ms": "250"}, 250 * time.Millisecond},
		{"http date", map[string]string{"Retry-After": now.Add(30 * time.Second).Format(http.TimeFormat)}, 30 * time.Second},
		{"date in the past", map[string]string{"Retry-After": now.Add(-time.Minute).Format(http.TimeFormat)}, 0},
		{"zero", map[string]string{"Retry-After": "0"}, 0},
		{"negative", map[string]string{"Retry-After": "-3"}, 0},
		{"garbage", map[string]string{"Retry-After": "soon"}, 0},
		{"bad ms falls back", map[string]string{"Retry-After": "2", "Retry-After-Ms": "x"}, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			if got := parseRetryAfter(h, now); got != tc.want {
				t.Errorf("parseRetryAfter = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	for range 20 { // jitter is random: check the bounds hold every time
		if d, ok := retryDelay(0, &rateLimitError{retryAfter: 4 * time.Second}); !ok || d < 4*time.Second || d > 5*time.Second {
			t.Fatalf("asked 4s: got %s, %v; want 4s-5s", d, ok)
		}
		if d, ok := retryDelay(0, &serverError{retryAfter: 2 * time.Second}); !ok || d < 2*time.Second || d > 2500*time.Millisecond {
			t.Fatalf("5xx asked 2s: got %s, %v; want 2s-2.5s", d, ok)
		}
		// A rate limit with no Retry-After backs off from 2s, a server error from 1s.
		if d, ok := retryDelay(0, &rateLimitError{}); !ok || d < time.Second || d > 3*time.Second {
			t.Fatalf("429 attempt 0: got %s, want 1s-3s", d)
		}
		if d, ok := retryDelay(2, &rateLimitError{}); !ok || d < 4*time.Second || d > 12*time.Second {
			t.Fatalf("429 attempt 2: got %s, want 4s-12s", d)
		}
		if d, ok := retryDelay(0, &serverError{}); !ok || d < 500*time.Millisecond || d > 1500*time.Millisecond {
			t.Fatalf("5xx attempt 0: got %s, want 0.5s-1.5s", d)
		}
	}
	if _, ok := retryDelay(0, &rateLimitError{retryAfter: maxRetryAfter + time.Second}); ok {
		t.Error("a wait past maxRetryAfter should not be retried")
	}
}

// rateLimitedServer answers 429 with retryAfter until it has refused `refuse`
// requests, then succeeds with an OpenAI response.
func rateLimitedServer(t *testing.T, refuse int, retryAfter string) (*httptest.Server, *int) {
	t.Helper()
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts <= refuse {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"[]"}}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &attempts
}

func TestRetry_HonorsRetryAfter(t *testing.T) {
	waits := recordSleeps(t)
	srv, attempts := rateLimitedServer(t, 1, "3")
	o := &OpenAI{apiKey: "k", model: "gpt-4o", baseURL: srv.URL, client: srv.Client()}

	if _, err := o.Review(context.Background(), ReviewRequest{UserPrompt: "x"}); err != nil {
		t.Fatalf("Review: %v", err)
	}
	if *attempts != 2 {
		t.Errorf("attempts = %d, want 2", *attempts)
	}
	got := waits()
	if len(got) != 1 || got[0] < 3*time.Second || got[0] > 3750*time.Millisecond {
		t.Errorf("waits = %v, want one wait of 3s plus jitter", got)
	}
}

// A server that asks for longer than maxRetryAfter gets its error back at
// once instead of a stalled review.
func TestRetry_GivesUpOnLongRetryAfter(t *testing.T) {
	waits := recordSleeps(t)
	srv, attempts := rateLimitedServer(t, 10, "120")
	o := &OpenAI{apiKey: "k", model: "gpt-4o", baseURL: srv.URL, client: srv.Client()}

	_, err := o.Review(context.Background(), ReviewRequest{UserPrompt: "x"})
	if err == nil {
		t.Fatal("expected the rate limit error")
	}
	if *attempts != 1 || len(waits()) != 0 {
		t.Errorf("attempts = %d, waits = %v; want 1 attempt and no wait", *attempts, waits())
	}
	if want := "rate limited (retry after 2m0s)"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

func TestIsAuthError_Wrapped(t *testing.T) {
	wrapped := fmt.Errorf("chunked review: %w", fmt.Errorf("chunk 2: %w", &authError{message: "bad key"}))
	if !IsAuthError(wrapped) {
		t.Error("IsAuthError should see through wrapping")
	}
	if IsAuthError(fmt.Errorf("x: %w", &rateLimitError{})) {
		t.Error("a wrapped rate limit is not an auth error")
	}
}

func TestDroppedConnection(t *testing.T) {
	timeout := &net.OpError{Op: "read", Net: "tcp", Err: &timeoutErr{}}
	for _, c := range []struct {
		name string
		err  error
		want bool
	}{
		{"reset", fmt.Errorf("reading response: %w", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}), true},
		{"broken pipe", fmt.Errorf("sending request: %w", syscall.EPIPE), true},
		{"closed early", fmt.Errorf("reading response: %w", io.ErrUnexpectedEOF), true},
		{"closed before answering", fmt.Errorf("sending request: %w", &url.Error{Op: "Post", URL: "u", Err: io.EOF}), true},
		{"GOAWAY", errors.New("reading response: http2: server sent GOAWAY and closed the connection"), true},
		{"connection lost", errors.New("sending request: http2: client connection lost"), true},
		{"refused", fmt.Errorf("sending request: %w", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), false},
		{"timeout", fmt.Errorf("reading response: %w", timeout), false},
		{"deadline", fmt.Errorf("reading response: %w", context.DeadlineExceeded), false},
		{"cancelled", fmt.Errorf("sending request: %w", context.Canceled), false},
		{"other", errors.New("parsing response: bad JSON"), false},
		{"nil", nil, false},
	} {
		if got := droppedConnection(c.err); got != c.want {
			t.Errorf("%s: droppedConnection(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}

type timeoutErr struct{}

func (*timeoutErr) Error() string   { return "i/o timeout" }
func (*timeoutErr) Timeout() bool   { return true }
func (*timeoutErr) Temporary() bool { return true }

// A connection the server drops mid-response is asked again on a new one.
func TestRetry_DroppedConnection(t *testing.T) {
	waits := recordSleeps(t)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			// Half a response, then the connection is gone.
			_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"choices\""))
			_ = conn.Close()
			return
		}
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"[]"}}]}`)
	}))
	t.Cleanup(srv.Close)
	o := &OpenAI{apiKey: "k", model: "gpt-4o", baseURL: srv.URL, client: srv.Client()}

	resp, err := o.Review(context.Background(), ReviewRequest{UserPrompt: "x"})
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if n := attempts.Load(); n != 2 || len(waits()) != 1 {
		t.Errorf("attempts = %d, waits = %v; want 2 attempts and one wait", n, waits())
	}
	// The dropped answer was billed for an amount not known.
	if !resp.Usage.CostMissing || resp.Calls != 2 {
		t.Errorf("usage %+v, calls %d; want the dropped answer counted, its cost unknown", resp.Usage, resp.Calls)
	}
}

// brokenBodies are each provider's empty answer from a model that finished
// normally, its good answer, and an empty answer a content filter withheld.
var brokenBodies = map[string][3]string{
	"openai": {
		`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`,
		`{"choices":[{"message":{"role":"assistant","content":"[]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`,
		`{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":0}}`,
	},
	"anthropic": {
		`{"content":[],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":10}}`,
		`{"content":[{"type":"text","text":"[]"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":20}}`,
		`{"content":[],"stop_reason":"refusal","usage":{"input_tokens":100,"output_tokens":0}}`,
	},
	"gemini": {
		`{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":10}}`,
		`{"candidates":[{"content":{"parts":[{"text":"[]"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":20}}`,
		`{"candidates":[{"content":{"parts":[]},"finishReason":"SAFETY"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":0}}`,
	},
}

// sequenceServer answers each request with the next of bodies (the last
// one again once they run out), all with status 200.
func sequenceServer(t *testing.T, bodies ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		_, _ = fmt.Fprint(w, bodies[min(i, len(bodies)-1)])
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// An empty answer from a model that finished normally is asked again, and
// both answers' usage counts.
func TestRetry_EmptyAnswer(t *testing.T) {
	for _, name := range providerNames {
		b := brokenBodies[name]
		if name == "ollama" {
			b = brokenBodies["openai"]
		}
		t.Run(name, func(t *testing.T) {
			srv, n := sequenceServer(t, b[0], b[1])
			resp, err := newTestProvider(name, srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000})
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			if n.Load() != 2 || resp.Content != "[]" {
				t.Errorf("%d requests, content %q; want 2 and the second answer", n.Load(), resp.Content)
			}
			if resp.Calls != 2 || resp.Usage.InputTokens != 200 || resp.Usage.OutputTokens < 30 {
				t.Errorf("calls %d, usage %+v; want both attempts counted", resp.Calls, resp.Usage)
			}
		})
	}
}

// An answer a content filter withheld is not asked again.
func TestRetry_WithheldAnswerNotRetried(t *testing.T) {
	for _, name := range providerNames {
		b := brokenBodies[name]
		if name == "ollama" {
			b = brokenBodies["openai"]
		}
		t.Run(name, func(t *testing.T) {
			srv, n := sequenceServer(t, b[2], b[1])
			_, err := newTestProvider(name, srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000})
			if err == nil || n.Load() != 1 {
				t.Errorf("%d requests, err %v; want one request and its error", n.Load(), err)
			}
		})
	}
}

// A body cut off mid-JSON is asked again; its usage is unknown, so the cost
// is marked incomplete. A prompt Gemini blocked (no candidates) is not.
func TestRetry_UnreadableBody(t *testing.T) {
	srv, n := sequenceServer(t, `{"choices":[{"message"`, brokenBodies["openai"][1])
	resp, err := newTestProvider("openai", srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000})
	if err != nil || n.Load() != 2 {
		t.Fatalf("%d requests, err %v; want 2 and success", n.Load(), err)
	}
	if !resp.Usage.CostMissing || resp.Calls != 2 {
		t.Errorf("usage %+v, calls %d; want the unread attempt's cost marked missing", resp.Usage, resp.Calls)
	}

	srv, n = sequenceServer(t, `{"promptFeedback":{"blockReason":"SAFETY"}}`, brokenBodies["gemini"][1])
	if _, err := newTestProvider("gemini", srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000}); err == nil || n.Load() != 1 {
		t.Errorf("blocked prompt: %d requests, err %v; want one request and its error", n.Load(), err)
	}
}

// A refusal is the model's answer, not a broken one: it is not asked again.
func TestRetry_RefusalNotRetried(t *testing.T) {
	srv, n := sequenceServer(t, `{"choices":[{"message":{"role":"assistant","content":"","refusal":"I can't help with that."},"finish_reason":"stop"}]}`, brokenBodies["openai"][1])
	_, err := newTestProvider("openai", srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000})
	if err == nil || !strings.Contains(err.Error(), "can't help") || n.Load() != 1 {
		t.Errorf("%d requests, err %v; want one request and the refusal", n.Load(), err)
	}
}

// A Gemini answer with no candidates that doesn't say the prompt was
// blocked is broken, and asked again.
func TestRetry_GeminiNoCandidates(t *testing.T) {
	srv, n := sequenceServer(t, `{}`, brokenBodies["gemini"][1])
	if _, err := newTestProvider("gemini", srv).Review(context.Background(), ReviewRequest{UserPrompt: "x", MaxTokens: 1000}); err != nil || n.Load() != 2 {
		t.Errorf("%d requests, err %v; want 2 and success", n.Load(), err)
	}
}

// One unread answer, however the request ends, leaves its cost unknown.
func TestSpent_OneUnreadAnswer(t *testing.T) {
	var s spent
	s.unread()
	var resp ReviewResponse
	s.into(&resp)
	if !resp.Usage.CostMissing || CallsOf(resp) != 1 {
		t.Errorf("usage %+v, calls %d; want one call with its cost unknown", resp.Usage, CallsOf(resp))
	}
}

// A request that fails before any answer may have been billed, unless its
// connection was never made: its cost is unknown, but it is not a call. A retried answer's tokens are summed.
func TestSpent_LostAndSummed(t *testing.T) {
	var s spent
	s.lost(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}) // never sent: cost known
	if s.usage.CostMissing {
		t.Error("a connection never made marked the cost unknown")
	}
	s.lost(context.DeadlineExceeded)
	s.answered(Usage{InputTokens: 100, OutputTokens: 20, CostReported: true})
	resp := ReviewResponse{Usage: Usage{InputTokens: 100, OutputTokens: 20, CostReported: true}, TokensUsed: 120}
	s.into(&resp)
	if !resp.Usage.CostMissing || CallsOf(resp) != 1 || resp.Usage.CostComplete() {
		t.Errorf("usage %+v, calls %d; want one call, cost incomplete", resp.Usage, CallsOf(resp))
	}

	s = spent{}
	s.answered(Usage{InputTokens: 100, OutputTokens: 10})
	s.answered(Usage{InputTokens: 100, OutputTokens: 20})
	resp = ReviewResponse{Usage: Usage{InputTokens: 100, OutputTokens: 20}, TokensUsed: 120}
	s.into(&resp)
	if resp.TokensUsed != 230 || resp.Calls != 2 {
		t.Errorf("tokens %d, calls %d; want 230 and 2", resp.TokensUsed, resp.Calls)
	}
}

func TestRateLimitBodyAndHook(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"insufficient_quota"}}`)
	}))
	defer srv.Close()

	var hooked time.Duration
	ctx := WithRateLimitHook(context.Background(), func(d time.Duration) {
		hooked = d
	})
	o := &OpenAI{apiKey: "k", model: "gpt-4o", baseURL: srv.URL, client: srv.Client()}
	_, err := o.Review(ctx, ReviewRequest{UserPrompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "insufficient_quota") {
		t.Fatalf("expected 429 body in error, got %v", err)
	}
	if hooked != maxRetryAfter {
		t.Errorf("rate limit hook got %v, want %v (capped at maxRetryAfter)", hooked, maxRetryAfter)
	}
}

func TestReadBounded(t *testing.T) {
	got, err := readBounded(strings.NewReader("hello"), 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("exact limit failed: %q, %v", got, err)
	}
	if _, err := readBounded(strings.NewReader("hello!"), 5); err == nil {
		t.Error("expected error when body exceeds limit")
	}
}
