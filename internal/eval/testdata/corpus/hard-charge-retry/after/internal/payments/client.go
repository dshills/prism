package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// ChargeRequest is a card charge for an order.
type ChargeRequest struct {
	OrderID       string
	AmountCents   int64
	Currency      string
	PaymentMethod string
	Description   string
}

func (r ChargeRequest) validate() error {
	switch {
	case r.OrderID == "":
		return errors.New("charge: no order")
	case r.AmountCents <= 0:
		return fmt.Errorf("charge order %s: amount %d is not positive", r.OrderID, r.AmountCents)
	case len(r.Currency) != 3:
		return fmt.Errorf("charge order %s: bad currency %q", r.OrderID, r.Currency)
	case r.PaymentMethod == "":
		return fmt.Errorf("charge order %s: no payment method", r.OrderID)
	}
	return nil
}

// Charge is the processor's record of a charge.
type Charge struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// DeclinedError is a charge the card issuer refused. Retrying will not help.
type DeclinedError struct {
	Code    string `json:"decline_code"`
	Message string `json:"message"`
}

func (e *DeclinedError) Error() string { return "card declined: " + e.Code }

// Client calls the card processor. A charge that fails in a way that may
// be temporary is tried again, up to maxAttempts times in all.
type Client struct {
	http        *http.Client
	baseURL     string
	keyID       string
	secret      []byte
	now         func() time.Time
	log         *slog.Logger
	maxAttempts int
	baseBackoff time.Duration
	maxBackoff  time.Duration
}

// NewClient returns a Client for the processor at baseURL.
func NewClient(baseURL, keyID string, secret []byte, log *slog.Logger) *Client {
	return &Client{
		http:        &http.Client{Timeout: 15 * time.Second},
		baseURL:     strings.TrimRight(baseURL, "/"),
		keyID:       keyID,
		secret:      secret,
		now:         time.Now,
		log:         log,
		maxAttempts: 4,
		baseBackoff: 250 * time.Millisecond,
		maxBackoff:  5 * time.Second,
	}
}

// Charge charges the order's payment method.
func (c *Client) Charge(ctx context.Context, req ChargeRequest) (Charge, error) {
	if err := req.validate(); err != nil {
		return Charge{}, err
	}
	var lastErr error
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		httpReq, err := c.newChargeRequest(ctx, req)
		if err != nil {
			return Charge{}, err
		}
		ch, retryAfter, err := c.do(httpReq)
		if err == nil {
			return ch, nil
		}
		lastErr = err
		if !retryable(err) || attempt == c.maxAttempts {
			break
		}
		wait := c.backoff(attempt, retryAfter)
		c.log.Warn("charge attempt failed", "order", req.OrderID, "attempt", attempt, "retry_in", wait, "err", err)
		if err := sleep(ctx, wait); err != nil {
			return Charge{}, fmt.Errorf("charge order %s: %w (after: %v)", req.OrderID, err, lastErr)
		}
	}
	return Charge{}, fmt.Errorf("charge order %s: %w", req.OrderID, lastErr)
}

// do sends one attempt. The duration is the processor's Retry-After, if it
// sent one.
func (c *Client) do(req *http.Request) (Charge, time.Duration, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return Charge{}, 0, &transportError{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, 0, &transportError{err: err}
	}

	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		var ch Charge
		if err := json.Unmarshal(body, &ch); err != nil {
			return Charge{}, 0, fmt.Errorf("decode charge: %w", err)
		}
		return ch, 0, nil
	case resp.StatusCode == http.StatusPaymentRequired:
		var d DeclinedError
		if err := json.Unmarshal(body, &d); err != nil || d.Code == "" {
			d.Code = "unknown"
		}
		return Charge{}, 0, &d
	default:
		return Charge{}, parseRetryAfter(resp.Header, c.now()), &StatusError{Code: resp.StatusCode, Body: snippet(body)}
	}
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
