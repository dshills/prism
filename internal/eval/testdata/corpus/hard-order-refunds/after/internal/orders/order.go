package orders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
)

// Status is where an order is in its life.
type Status string

const (
	StatusPending          Status = "pending"
	StatusPaid             Status = "paid"
	StatusPartiallyShipped Status = "partially_shipped"
	StatusShipped          Status = "shipped"
	StatusRefunded         Status = "refunded"
	StatusCancelled        Status = "cancelled"
)

// transitions are the statuses an order may move to from each status.
var transitions = map[Status][]Status{
	StatusPending:          {StatusPaid, StatusCancelled},
	StatusPaid:             {StatusPartiallyShipped, StatusShipped, StatusCancelled},
	StatusPartiallyShipped: {StatusPartiallyShipped, StatusShipped},
	StatusShipped:          {StatusRefunded},
}

// ErrConflict is returned by Repo.Save when the order changed since it was
// read.
var ErrConflict = errors.New("orders: changed by someone else")

// StateError is an action the order's status does not allow.
type StateError struct {
	ID       string
	From, To Status
}

func (e *StateError) Error() string {
	return fmt.Sprintf("order %s: cannot go from %s to %s", e.ID, e.From, e.To)
}

// Line is one product on an order. A line ships whole or is cancelled
// whole.
type Line struct {
	SKU       string
	Qty       int
	UnitCents int64
	Shipped   bool
	Cancelled bool
}

// Cents is the line's price.
func (l Line) Cents() int64 { return int64(l.Qty) * l.UnitCents }

func (l Line) open() bool { return !l.Shipped && !l.Cancelled }

// Order is a customer's order.
type Order struct {
	ID            string
	PaymentID     string
	Status        Status
	Lines         []Line
	RefundedCents int64
	Version       int64
}

// Total is what the customer paid for the order.
func (o *Order) Total() int64 {
	var sum int64
	for _, l := range o.Lines {
		sum += l.Cents()
	}
	return sum
}

func (o *Order) moveTo(next Status) error {
	if !slices.Contains(transitions[o.Status], next) {
		return &StateError{ID: o.ID, From: o.Status, To: next}
	}
	o.Status = next
	return nil
}

// Repo stores orders. Save fails with ErrConflict if the order's Version
// is not the stored one, and otherwise increments it.
type Repo interface {
	Get(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, o *Order) error
}

// Payments refunds card payments. The processor carries out a refund with
// a given key once, however many times it is asked.
type Payments interface {
	Refund(ctx context.Context, paymentID string, cents int64, key string) error
}

// Service carries out order actions.
type Service struct {
	repo Repo
	pay  Payments
	log  *slog.Logger
}

// NewService returns a Service.
func NewService(repo Repo, pay Payments, log *slog.Logger) *Service {
	return &Service{repo: repo, pay: pay, log: log}
}

// update loads the order, changes it and saves it. A conflict is returned
// to the caller, whose request is retried as a whole; the refund keys make
// that safe.
func (s *Service) update(ctx context.Context, id string, change func(*Order) error) error {
	o, err := s.repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := change(o); err != nil {
		return err
	}
	return s.repo.Save(ctx, o)
}
