package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
)

const chargesPath = "/v1/charges"

// chargePayload is the processor's charge request. requested_at is part of
// what is signed; the processor refuses a request more than five minutes
// old, so a captured request cannot be replayed later.
type chargePayload struct {
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	PaymentMethod string `json:"payment_method"`
	Reference     string `json:"reference"`
	Description   string `json:"description,omitempty"`
	RequestedAt   int64  `json:"requested_at"`
}

// newChargeRequest builds a signed request for one attempt at the charge.
// Each attempt needs its own request: a sent request's body is used up.
func (c *Client) newChargeRequest(ctx context.Context, req ChargeRequest) (*http.Request, error) {
	body, err := json.Marshal(chargePayload{
		Amount:        req.AmountCents,
		Currency:      strings.ToUpper(req.Currency),
		PaymentMethod: req.PaymentMethod,
		Reference:     req.OrderID,
		Description:   req.Description,
		RequestedAt:   c.now().Unix(),
	})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+chargesPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Idempotency-Key", idempotencyKey(body))
	httpReq.Header.Set("X-Key-Id", c.keyID)
	httpReq.Header.Set("X-Signature", c.sign(http.MethodPost, chargesPath, body))
	return httpReq, nil
}

// idempotencyKey names a charge to the processor, which carries out the
// first request with a key and answers later ones with its result.
func idempotencyKey(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

// sign is the processor's request signature: HMAC-SHA256 of the method,
// the path and the body, each on its own line.
func (c *Client) sign(method, path string, body []byte) string {
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte(method))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(path))
	mac.Write([]byte{'\n'})
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
