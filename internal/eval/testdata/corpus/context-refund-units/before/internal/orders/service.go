package orders

import (
	"context"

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
