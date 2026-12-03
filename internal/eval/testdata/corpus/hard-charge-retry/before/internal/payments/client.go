package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// ChargeRequest is a card charge for an order.
type ChargeRequest struct {
	OrderID       string
	AmountCents   int64
	Currency      string
	PaymentMethod string
}

// Charge is the processor's record of a charge.
type Charge struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// Client calls the card processor.
type Client struct {
	http    *http.Client
	baseURL string
	keyID   string
	secret  []byte
}

// NewClient returns a Client for the processor at baseURL.
func NewClient(baseURL, keyID string, secret []byte) *Client {
	return &Client{http: &http.Client{Timeout: 15 * time.Second}, baseURL: baseURL, keyID: keyID, secret: secret}
}

// Charge charges the order's payment method.
func (c *Client) Charge(ctx context.Context, req ChargeRequest) (Charge, error) {
	body, err := json.Marshal(map[string]any{
		"amount":         req.AmountCents,
		"currency":       req.Currency,
		"payment_method": req.PaymentMethod,
		"reference":      req.OrderID,
	})
	if err != nil {
		return Charge{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/charges", bytes.NewReader(body))
	if err != nil {
		return Charge{}, err
	}
	mac := hmac.New(sha256.New, c.secret)
	mac.Write(body)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Key-Id", c.keyID)
	httpReq.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return Charge{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return Charge{}, fmt.Errorf("charge order %s: %s", req.OrderID, resp.Status)
	}
	var ch Charge
	if err := json.NewDecoder(resp.Body).Decode(&ch); err != nil {
		return Charge{}, fmt.Errorf("charge order %s: %w", req.OrderID, err)
	}
	return ch, nil
}
