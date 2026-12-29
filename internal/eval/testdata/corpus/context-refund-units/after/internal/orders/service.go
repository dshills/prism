package orders

import (
	"context"
	"fmt"

	"example.com/svc/internal/payments"
)

// Store keeps orders.
type Store interface {
	Get(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, o *Order) error
}

// Service acts on orders.
type Service struct {
	store   Store
	gateway *payments.Gateway
}

func NewService(s Store, g *payments.Gateway) *Service {
	return &Service{store: s, gateway: g}
}

// Cancel refunds an order in full and marks it refunded. Cancelling an order
// twice refunds it once.
func (s *Service) Cancel(ctx context.Context, id string) error {
	o, err := s.store.Get(ctx, id)
	if err != nil {
		return fmt.Errorf("loading order %s: %w", id, err)
	}
	if o.Refunded {
		return nil
	}
	if err := s.gateway.Refund(ctx, o.ChargeID, o.Total); err != nil {
		return fmt.Errorf("refunding order %s: %w", id, err)
	}
	o.Refunded = true
	return s.store.Save(ctx, o)
}
