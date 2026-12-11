package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
)

func TestRefusedOutputLimit(t *testing.T) {
	for _, c := range []struct {
		name      string
		err       error
		requested int
		want      int
		ok        bool
	}{
		{"anthropic", &requestError{status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 65536 > 64000, which is the maximum allowed number of output tokens for claude-sonnet-4-5-20250929"}}`},
			65536, 64000, true},
		{"openai", &requestError{status: 400, body: `{"error":{"message":"max_tokens is too large: 65536. This model supports at most 32768 completion tokens, whereas you provided 65536.","param":"max_tokens"}}`},
			65536, 32768, true},
		{"openai max_completion_tokens", &requestError{status: 400, body: `{"error":{"message":"max_completion_tokens is too large: 32768. This model supports at most 16,384 completion tokens"}}`},
			32768, 16384, true},
		{"gemini exclusive bound", &requestError{status: 400, body: `{"error":{"message":"The specified maxOutputTokens value is out of range: supported range is [1, 8193)"}}`},
			32768, 8192, true},
		// Only a range's end is exclusive, not any number before a ')'.
		{"parenthesized number", &requestError{status: 400, body: `{"error":{"message":"max_output_tokens is limited to 8192 (context window 131072)"}}`},
			65536, 8192, true},
		{"parenthesized cap", &requestError{status: 400, body: `{"error":{"message":"max_tokens too large (at most 16384)"}}`},
			32768, 16384, true},
		// A cued number wins over a larger one the refusal also quotes.
		{"cued over larger", &requestError{status: 400, body: `{"error":{"message":"max_tokens: at most 8192 output tokens for this model; your prompt used 30,000 tokens"}}`},
			65536, 8192, true},
		{"cue after an earlier number", &requestError{status: 400, body: `{"error":{"message":"max_tokens: 65536 > 64000, which is the maximum; the prompt has 40000 tokens"}}`},
			65536, 64000, true},
		// A cue must sit right before its number: a context window or rate
		// limit quoted near cue words is not the cap.
		{"context window near a cue word", &requestError{status: 400, body: `{"error":{"message":"max_tokens exceeds the output limit of 4096 (maximum context length 128000 tokens)"}}`},
			200000, 4096, true},
		{"rate limit before the cap", &requestError{status: 400, body: `{"error":{"message":"rate limit 1000 exceeded; max_tokens cap 4096"}}`},
			65536, 4096, true},
		{"rate limit with a loose cue word", &requestError{status: 400, body: `{"error":{"message":"rate limit is 1000 requests/min; max_tokens 4096"}}`},
			65536, 4096, true},
		{"cue across a newline", &requestError{status: 400, body: "max_tokens: maximum:\n8192\n(prompt 30000 tokens)"},
			65536, 8192, true},
		{"less-or-equal bound", &requestError{status: 400, body: `{"error":{"message":"max_tokens must be <= 8192 (prompt: 30000 tokens)"}}`},
			65536, 8192, true},
		// A strict bound is one past the most allowed.
		{"strict less-than bound", &requestError{status: 400, body: `{"error":{"message":"max_tokens must be < 8192"}}`},
			65536, 8191, true},
		// A rate or request limit is never the output cap, even when cued.
		{"rate limit of", &requestError{status: 400, body: `{"error":{"message":"max_tokens 65536 exceeds cap 4096; rate limit of 1000 requests"}}`},
			65536, 4096, true},
		// Words that merely contain a rate word do not count.
		{"requested and generated", &requestError{status: 400, body: `{"error":{"message":"max_tokens requested must be < 8192 tokens generated"}}`},
			65536, 8191, true},
		{"requests before the cap", &requestError{status: 400, body: `{"error":{"message":"requests: max_tokens < 8192"}}`},
			65536, 8191, true},
		{"tokens per minute", &requestError{status: 400, body: `{"error":{"message":"max_tokens 65536 exceeds the cap of 16384 output tokens; account limit of 1000 tokens per minute"}}`},
			65536, 16384, true},
		{"tokens/min", &requestError{status: 400, body: `{"error":{"message":"max_tokens limited to 4096; account limit of 10000 tokens/min"}}`},
			65536, 4096, true},
		{"long rate clause", &requestError{status: 400, body: `{"error":{"message":"max_tokens exceeds cap 4096; rate limit for your account is at most 10000"}}`},
			65536, 4096, true},
		// A number on the right of "<" with a number on its left is only
		// compared with, usually the one requested; it is never the cap.
		{"comparison with the request", &requestError{status: 400, body: `{"error":{"message":"max_tokens: 4096 < 65536"}}`},
			65536, 4096, true},
		{"rate per numeric interval", &requestError{status: 400, body: `{"error":{"message":"max_tokens exceeds cap 4096; account limit of 10000 tokens per 1 minute"}}`},
			65536, 4096, true},
		{"rate per seconds", &requestError{status: 400, body: `{"error":{"message":"max_tokens exceeds cap 4096 (limit of 30000 tokens / 60 seconds)"}}`},
			65536, 4096, true},
		// A cap after a rate limit in the same clause is still the cap.
		{"cap after a rate limit", &requestError{status: 400, body: `{"error":{"message":"rate limit of 1000 requests and max_tokens cap 4096"}}`},
			65536, 4096, true},
		{"comma after a number ends its clause", &requestError{status: 400, body: `{"error":{"message":"rate limit of 1000, max_tokens is limited to 4096"}}`},
			65536, 4096, true},
		{"rate interval is not a cap", &requestError{status: 400, body: `{"error":{"message":"max_tokens: account limit 10000 tokens per 3600 seconds; cap 4096"}}`},
			65536, 4096, true},
		// The digit ending a model name is not a number compared with.
		{"model name before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens for gpt-4 < 8192"}}`},
			65536, 8191, true},
		{"model tag before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens for llama:3 < 8192"}}`},
			65536, 8191, true},
		// After a colon, an output field's value or a number too large for
		// a tag is a number compared with.
		{"field value with no space before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens:4096 < 8192"}}`},
			65536, 4096, true},
		{"longest field's value before <", &requestError{status: 400, body: `{"error":{"message":"max_completion_tokens:4096 < 8192"}}`},
			65536, 4096, true},
		{"camelCase field value before <", &requestError{status: 400, body: `{"error":{"message":"maxOutputTokens:4,096 < 8192"}}`},
			65536, 4096, true},
		{"large value after a colon before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens limit:4096 < 8192"}}`},
			65536, 4096, true},
		// A comparison with the request itself leaves its right side the
		// bound, as it is after a model's tag, however large.
		{"request left of <", &requestError{status: 400, body: `{"error":{"message":"max_tokens:65536 < 8192"}}`},
			65536, 8191, true},
		{"request left of <=", &requestError{status: 400, body: `{"error":{"message":"max_tokens: 65536 <= 8192"}}`},
			65536, 8192, true},
		{"unrelated comparison above the request", &requestError{status: 400, body: `{"error":{"message":"max_tokens is invalid; input tokens: 131072 < 32768"}}`},
			65536, 0, false},
		{"dated model tag before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens for model:20241022 < 8192"}}`},
			65536, 8191, true},
		{"four-digit model tag before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens for mistral-large:2407 < 8192"}}`},
			65536, 8191, true},
		{"decimal field value before <", &requestError{status: 400, body: `{"error":{"message":"max_tokens:4096.0 < 8192"}}`},
			65536, 4096, true},
		{"decimal left of <", &requestError{status: 400, body: `{"error":{"message":"max_tokens: 4096.0 < 8192"}}`},
			65536, 4096, true},
		{"right side of a comparison", &requestError{status: 400, body: `{"error":{"message":"max_tokens: 4096 < 8192"}}`},
			65536, 4096, true},
		{"rate whose subject is max_tokens", &requestError{status: 400, body: `{"error":{"message":"max_tokens cap 4096; rate limit for max_tokens is at most 10000"}}`},
			65536, 4096, true},
		{"requests per minute", &requestError{status: 400, body: `{"error":{"message":"max_tokens is limited to 16000 for this tier (up to 30000 requests per day)"}}`},
			65536, 16000, true},
		// With no cue, the largest number below the request still stands.
		{"uncued", &requestError{status: 400, body: `{"error":{"message":"max_tokens 65536 invalid for model, use 16384"}}`},
			65536, 16384, true},
		// Lowercasing can change byte lengths; the cue window must not
		// shift or panic on such text.
		{"non-ASCII before the number", &requestError{status: 400, body: "{\"error\":{\"message\":\"\u0130\u0130\u0130 İİİ max_tokens: at most 4096\"}}"},
			8192, 4096, true},
		{"unrelated 400 with numbers", &requestError{status: 400, body: `{"error":{"message":"prompt is too long: 210000 tokens > 200000 maximum"}}`},
			32768, 0, false},
		{"context window error mentioning max_tokens", &requestError{status: 400, body: `{"error":{"message":"max_tokens error; input tokens 16000 exceeds context window 128000"}}`},
			32768, 0, false},
		{"names the field but no smaller number", &requestError{status: 400, body: `{"error":{"message":"max_tokens must be an integer"}}`},
			32768, 0, false},
		{"server error", &requestError{status: 500, body: `max_tokens: 65536 > 64000`}, 65536, 0, false},
		{"not a request error", errors.New("max_tokens: 65536 > 64000"), 65536, 0, false},
		{"nil", nil, 65536, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := refusedOutputLimit(c.err, c.requested)
			if got != c.want || ok != c.ok {
				t.Errorf("refusedOutputLimit = %d, %v; want %d, %v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestOutputCap_Limit(t *testing.T) {
	var c outputCap
	if got := c.limit(65536); got != 65536 {
		t.Errorf("no cap learned: %d, want 65536", got)
	}
	c.max.Store(32768)
	for _, tc := range []struct{ in, want int }{{65536, 32768}, {32768, 32768}, {4096, 4096}, {0, 0}} {
		if got := c.limit(tc.in); got != tc.want {
			t.Errorf("limit(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// A model that refuses the output limit is asked again at the cap it names,
// with structured output and effort still on, and later requests start at
// that cap.
func TestOutputCap_LearnedFromRefusal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		cap   int
		make  func(rs *recordingServer, t *testing.T) Reviewer
	}{
		{"openai", "max_tokens", 32768, func(rs *recordingServer, t *testing.T) Reviewer {
			srv := rs.start(t, func(body map[string]any, w http.ResponseWriter) {
				if n := int(body["max_tokens"].(float64)); n > 32768 {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"error":{"message":"max_tokens is too large: %d. This model supports at most 32768 completion tokens"}}`, n)
					return
				}
				openaiAnswer(w, `{"findings":[]}`)
			})
			return &OpenAI{apiKey: "k", model: "gpt-4.1-mini", baseURL: srv.URL, client: srv.Client()}
		}},
		{"anthropic", "max_tokens", 64000, func(rs *recordingServer, t *testing.T) Reviewer {
			srv := rs.start(t, func(body map[string]any, w http.ResponseWriter) {
				if n := int(body["max_tokens"].(float64)); n > 64000 {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: %d > 64000, which is the maximum allowed number of output tokens for claude-test"}}`, n)
					return
				}
				_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"{\"findings\":[]}"}],"usage":{"input_tokens":5,"output_tokens":5}}`)
			})
			return &Anthropic{apiKey: "k", model: "claude-test", client: &http.Client{
				Transport: &rewriteTransport{base: srv.Client().Transport, baseURL: srv.URL},
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs := &recordingServer{}
			r := tc.make(rs, t)
			req := ReviewRequest{UserPrompt: "x", MaxTokens: 65536, Output: testOutput, Effort: "high"}
			if resp, err := r.Review(context.Background(), req); err != nil || resp.Content != `{"findings":[]}` {
				t.Fatalf("Review = %q, %v", resp.Content, err)
			}
			reqs := rs.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests, want 2 (refused, then at the cap)", len(reqs))
			}
			if got := int(reqs[1][tc.field].(float64)); got != tc.cap {
				t.Errorf("retry asked for %d, want %d", got, tc.cap)
			}
			if !hasStructuredOutput(reqs[1]) {
				t.Error("the retry dropped structured output: a refused limit is not a refused schema")
			}

			if _, err := r.Review(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			reqs = rs.requests()
			if len(reqs) != 3 || int(reqs[2][tc.field].(float64)) != tc.cap {
				t.Errorf("the next review should start at the learned cap in one request; got %d requests", len(reqs))
			}
		})
	}
}

// An endpoint that refuses the effort, then the limit of the request sent
// without it, keeps structured output: the limit refusal ends sendOptional's
// attempts, sendCapped asks again within the cap, and only the effort is
// switched off.
func TestOutputCap_RefusalAfterEffortRefusal(t *testing.T) {
	rs := &recordingServer{}
	srv := rs.start(t, func(body map[string]any, w http.ResponseWriter) {
		switch {
		case body["reasoning_effort"] != nil:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Unrecognized request argument: reasoning_effort"}}`)
		case int(body["max_tokens"].(float64)) > 32768:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"max_tokens is too large. This model supports at most 32768 completion tokens"}}`)
		default:
			openaiAnswer(w, `{"findings":[]}`)
		}
	})
	o := &OpenAI{apiKey: "k", model: "m", baseURL: srv.URL, client: srv.Client()}
	req := ReviewRequest{UserPrompt: "x", MaxTokens: 65536, Output: testOutput, Effort: "high"}
	if _, err := o.Review(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for i, body := range rs.requests() {
		if !hasStructuredOutput(body) {
			t.Errorf("request %d dropped structured output", i+1)
		}
	}
	if !o.schema.use(testOutput) || o.effort.use("high") {
		t.Errorf("want the schema kept and the effort switched off; schema %v, effort %v", o.schema.use(testOutput), o.effort.use("high"))
	}
}

// hasStructuredOutput reports whether a request body asks for structured
// output in either provider's form.
func hasStructuredOutput(body map[string]any) bool {
	if _, ok := body["response_format"]; ok {
		return true
	}
	oc, ok := body["output_config"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = oc["format"]
	return ok
}

func TestTrailingNumber(t *testing.T) {
	for in, want := range map[string]int{
		"max_tokens: 4096": 4096, "4096": 4096, "(65,536": 65536, "x = 12": 12,
		"1.5": 1, "max_tokens: 4096.0": 4096, "limit: 7": 7,
		"max_tokens:4096": 4096, "maxOutputTokens:4,096": 4096, "max_tokens:7": 7, "limit:4096": 4096,
		"gpt-4": -1, "v4": -1, "model_2": -1, "gpt-4.1": -1, "llama:3": -1, "mistral-large:2407": -1, "model:20241022": -1, "for": -1, "": -1, "a,": -1, ".5": -1,
	} {
		got, ok := trailingNumber(in)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("trailingNumber(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
}
