package payments

import (
	"context"
	"errors"
)

// Client sends requests to the card processor.
type Client interface {
	Post(ctx context.Context, path string, body map[string]any) error
}

// Gateway moves money through the card processor.
type Gateway struct{ client Client }

func NewGateway(c Client) *Gateway { return &Gateway{client: c} }

// Refund returns amount to the card that paid chargeID. The processor counts
// in the currency's smallest unit, so amount is in cents.
func (g *Gateway) Refund(ctx context.Context, chargeID string, amount int64) error {
	if amount <= 0 {
		return errors.New("refund: amount must be positive")
	}
	return g.client.Post(ctx, "/refunds", map[string]any{"charge": chargeID, "amount": amount})
}
