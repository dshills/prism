package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// scripted answers each request with the next of its replies, and repeats the
// last.
type reply struct {
	status int
	body   string
}

func scripted(t *testing.T, replies ...reply) (*httptest.Server, *int) {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r := replies[min(n, len(replies)-1)]
		n++
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, r.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

const okBody = `{"choices":[{"message":{"content":"[]"},"finish_reason":"stop"}]}`

// A router can answer 200 and then fail: the error is in the body, with the
// status it would have had.
func TestOpenAI_ErrorInSuccessBody(t *testing.T) {
	for name, tt := range map[string]struct {
		first     string
		wantCalls int
		wantErr   string
		auth      bool
	}{
		"overloaded":    {`{"error":{"code":502,"message":"upstream down"}}`, 2, "", false},
		"rate limited":  {`{"error":{"code":"429","message":"slow down"}}`, 2, "", false},
		"no status":     {`{"error":{"code":"weird","message":"odd"}}`, 2, "", false},
		"failed midway": {`{"choices":[{"message":{"content":"[{"},"finish_reason":"error","error":{"code":502,"message":"cut"}}]}`, 2, "", false},
		"bad request":   {`{"error":{"code":400,"message":"too long"}}`, 1, "too long", false},
		"bad key":       {`{"error":{"code":401,"message":"no such key"}}`, 1, "no such key", true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, calls := scripted(t, reply{200, tt.first}, reply{200, okBody})
			o := &OpenAI{model: "m", baseURL: srv.URL, client: srv.Client()}
			resp, err := o.Review(context.Background(), ReviewRequest{UserPrompt: "x"})
			if *calls != tt.wantCalls || IsAuthError(err) != tt.auth {
				t.Errorf("%d calls, err %v", *calls, err)
			}
			if tt.wantErr == "" && (err != nil || resp.Content != "[]") {
				t.Errorf("content %q, err %v; want the second answer", resp.Content, err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestRequestTimeoutIsRetried(t *testing.T) {
	srv, calls := scripted(t, reply{http.StatusRequestTimeout, "timed out"}, reply{200, okBody})
	o := &OpenAI{model: "m", baseURL: srv.URL, client: srv.Client()}
	if _, err := o.Review(context.Background(), ReviewRequest{UserPrompt: "x"}); err != nil || *calls != 2 {
		t.Errorf("%d calls, err %v", *calls, err)
	}
}

// An answer that ran out of context window is cut off, not complete.
func TestAnthropic_ContextWindowExceededIsTruncated(t *testing.T) {
	srv, _ := scripted(t, reply{200, `{"content":[{"type":"text","text":"[{"}],"stop_reason":"model_context_window_exceeded"}`})
	a := &Anthropic{apiKey: "k", model: "m", client: &http.Client{Transport: &rewriteTransport{baseURL: srv.URL}}}
	if _, err := a.Review(context.Background(), ReviewRequest{UserPrompt: "x"}); !IsTruncated(err) {
		t.Errorf("err = %v, want truncated", err)
	}
}

func TestCutBytes(t *testing.T) {
	long := strings.Repeat("é", 300)
	for n := range 10 {
		if got := cutBytes(long, n); !utf8.ValidString(got) || len(got) > n {
			t.Errorf("cutBytes(%d) = %q", n, got)
		}
	}
	if !utf8.ValidString(brief("x"+long)) || !utf8.ValidString(trimSnippet("x"+long, 100)) {
		t.Error("cut inside a character")
	}
}

func TestDefaults_LMStudioIsLocal(t *testing.T) {
	if DefaultRPM("lmstudio") != DefaultRPM("ollama") || DefaultMaxConcurrency("lmstudio") != DefaultMaxConcurrency("ollama") {
		t.Error("lmstudio is limited like a cloud provider")
	}
}
