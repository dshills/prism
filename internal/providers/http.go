package providers

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// maxResponseBodyBytes bounds response reads so a misbehaving or hostile
	// endpoint cannot exhaust memory.
	maxResponseBodyBytes = 32 << 20 // 32 MiB
	// maxRateLimitBodySnippet caps how much of a 429 response body is kept in
	// rateLimitError diagnostics.
	maxRateLimitBodySnippet = 512
)

// sharedTransport pools keep-alive connections across concurrent chunks and
// reviews. Go's http.DefaultTransport limits MaxIdleConnsPerHost to 2, which
// causes TCP/TLS handshake churn whenever concurrency exceeds 2.
var sharedTransport = newSharedTransport()

func newSharedTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 64
	t.MaxIdleConnsPerHost = 16
	t.IdleConnTimeout = 90 * time.Second
	return t
}

// newHTTPClient returns an http.Client using sharedTransport and timeout.
func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: sharedTransport,
		Timeout:   timeout,
	}
}

// readBounded reads up to limit bytes from r. If r contains more than limit
// bytes, it returns an error without buffering the remainder.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeded %d byte limit", limit)
	}
	return data, nil
}

// doJSONRequest posts payload to url with retries, bounded response reads,
// unified HTTP error classification, rate-limit hook notification, and spent
// token/call accounting. parse is invoked only on HTTP 200 responses.
func doJSONRequest(
	ctx context.Context,
	client *http.Client,
	url string,
	headers map[string]string,
	payload []byte,
	provider, model string,
	parse func(body []byte, resp *ReviewResponse, cost *spent) error,
) (ReviewResponse, error) {
	var (
		resp ReviewResponse
		cost spent
	)
	err := retryWithBackoff(ctx, 3, func() error {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("creating request: %w", err)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			if v != "" {
				httpReq.Header.Set(k, v)
			}
		}

		httpResp, err := client.Do(httpReq)
		if err != nil {
			cost.lost(err)
			return fmt.Errorf("sending request: %w", err)
		}
		defer func() { _ = httpResp.Body.Close() }()

		respBody, err := readBounded(httpResp.Body, maxResponseBodyBytes)
		if err != nil {
			if httpResp.StatusCode == http.StatusOK {
				cost.unread() // answered, and billed, before the read failed
			}
			return fmt.Errorf("reading response: %w", err)
		}

		if httpResp.StatusCode == http.StatusTooManyRequests {
			rlErr := newRateLimitError(httpResp.Header, string(respBody))
			pause := rlErr.retryAfter
			if pause <= 0 {
				pause = 2 * time.Second
			}
			if pause > maxRetryAfter {
				pause = maxRetryAfter
			}
			notifyRateLimit(ctx, pause)
			return rlErr
		}
		if httpResp.StatusCode == http.StatusUnauthorized || httpResp.StatusCode == http.StatusForbidden {
			return &authError{message: string(respBody)}
		}
		if httpResp.StatusCode >= 500 || httpResp.StatusCode == http.StatusRequestTimeout {
			return newServerError(httpResp.StatusCode, httpResp.Header, string(respBody))
		}
		if httpResp.StatusCode != http.StatusOK {
			return &requestError{status: httpResp.StatusCode, body: string(respBody)}
		}

		return parse(respBody, &resp, &cost)
	})
	cost.into(&resp)
	if resp.Provider == "" && (resp.Calls > 0 || resp.Usage != (Usage{})) {
		resp.Provider = provider
		resp.Model = model
	}
	return resp, err
}

func trimSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return strings.TrimSpace(cutBytes(s, maxLen)) + "..."
}

// cutBytes is s cut to at most n bytes, never inside a character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
