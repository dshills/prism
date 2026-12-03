package orders

import (
	"context"
	"errors"
	"fmt"
)

// Status is where an order is in its life.
type Status string

const (
	StatusPending   Status = "pending"
	StatusPaid      Status = "paid"
	StatusShipped   Status = "shipped"
	StatusRefunded  Status = "refunded"
	StatusCancelled Status = "cancelled"
)

// ErrState is returned for an action the order's status does not allow.
var ErrState = errors.New("orders: not allowed in this status")

// Line is one product on an order.
type Line struct {
	SKU       string
	Qty       int
	UnitCents int64
}

// Order is a customer's order.
type Order struct {
	ID            string
	PaymentID     string
	Status        Status
	Lines         []Line
	RefundedCents int64
}

// Total is what the customer paid for the order.
func (o *Order) Total() int64 {
	var sum int64
	for _, l := range o.Lines {
		sum += int64(l.Qty) * l.UnitCents
	}
	return sum
}

// Repo stores orders.
type Repo interface {
	Get(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, o *Order) error
}

// Payments refunds card payments.
type Payments interface {
	Refund(ctx context.Context, paymentID string, cents int64) error
}

// Service carries out order actions.
type Service struct {
	repo Repo
	pay  Payments
}

// NewService returns a Service.
func NewService(repo Repo, pay Payments) *Service {
	return &Service{repo: repo, pay: pay}
}

// Ship marks a paid order shipped.
func (s *Service) Ship(ctx context.Context, id string) error {
	o, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if o.Status != StatusPaid {
		return fmt.Errorf("ship order %s: %w", id, ErrState)
	}
	o.Status = StatusShipped
	return s.repo.Save(ctx, o)
}

// Refund refunds a shipped order the customer sent back.
func (s *Service) Refund(ctx context.Context, id string) error {
	o, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if o.Status != StatusShipped {
		return fmt.Errorf("refund order %s: %w", id, ErrState)
	}
	amount := o.Total()
	if err := s.pay.Refund(ctx, o.PaymentID, amount); err != nil {
		return err
	}
	o.Status = StatusRefunded
	o.RefundedCents += amount
	return s.repo.Save(ctx, o)
}
