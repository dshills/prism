package providers

import (
	"context"
	"io"
	"net/http"
	"testing"
)

func TestNewOpenRouter(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	if _, err := New("openrouter", "amazon/ergo-1.0"); err == nil {
		t.Error("no key: no error")
	}
	t.Setenv("OPENROUTER_API_KEY", "ork")
	t.Setenv("OPENROUTER_API_URL", "")
	p, err := New("openrouter", "amazon/ergo-1.0")
	if err != nil {
		t.Fatal(err)
	}
	o, _ := p.(*OpenAI)
	if p.Name() != "openrouter" || o == nil || o.baseURL != "https://openrouter.ai/api/v1/chat/completions" {
		t.Errorf("provider %q = %+v", p.Name(), p)
	}
	t.Setenv("OPENROUTER_API_URL", "https://proxy.example/api/v1/")
	p2, err := NewOpenRouter("m")
	if err != nil {
		t.Fatal(err)
	}
	if p2.baseURL != "https://proxy.example/api/v1/chat/completions" {
		t.Errorf("OPENROUTER_API_URL: %q", p2.baseURL)
	}
}

// A review goes to OPENROUTER_API_URL's chat completions with the key, the
// vendor/model id, max_tokens, structured output and the reasoning effort,
// and the cost OpenRouter reports comes back with the usage.
func TestOpenRouter_Review(t *testing.T) {
	rs := &recordingServer{}
	var auth, path string
	srv := rs.start(t, func(_ map[string]any, w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{\"findings\":[]}"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":900,"completion_tokens":120,"cost":0.0123,"is_byok":false,
			"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":100}}}`)
	})
	srv.Config.Handler = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth, path = r.Header.Get("Authorization"), r.URL.Path
			next.ServeHTTP(w, r)
		})
	}(srv.Config.Handler)
	t.Setenv("OPENROUTER_API_KEY", "ork-test")
	t.Setenv("OPENROUTER_API_URL", srv.URL+"/api/v1")
	p, err := NewOpenRouter("amazon/ergo-1.0")
	if err != nil {
		t.Fatal(err)
	}
	p.client = srv.Client()

	resp, err := p.Review(context.Background(), ReviewRequest{SystemPrompt: "s", UserPrompt: "u", MaxTokens: 8192, Output: testOutput, Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer ork-test" || path != "/api/v1/chat/completions" {
		t.Errorf("auth %q, path %q", auth, path)
	}
	body := rs.requests()[0]
	if body["model"] != "amazon/ergo-1.0" || body["max_tokens"] != float64(8192) || body["max_completion_tokens"] != nil ||
		body["reasoning_effort"] != "low" || body["response_format"] == nil {
		t.Errorf("request = %v", body)
	}
	want := Usage{InputTokens: 900, OutputTokens: 120, ReasoningTokens: 100, ReportedCostUSD: 0.0123, CostReported: true}
	if resp.Content != `{"findings":[]}` || resp.Provider != "openrouter" || resp.Model != "amazon/ergo-1.0" || resp.Usage != want {
		t.Errorf("response = %+v", resp)
	}
}
