package orders

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// ShipLines records that the warehouse shipped the lines with these SKUs.
func (s *Service) ShipLines(ctx context.Context, id string, skus []string) error {
	if len(skus) == 0 {
		return fmt.Errorf("ship order %s: no lines", id)
	}
	return s.update(ctx, id, func(o *Order) error {
		for _, sku := range skus {
			i := slices.IndexFunc(o.Lines, func(l Line) bool { return l.SKU == sku && l.open() })
			if i < 0 {
				return fmt.Errorf("ship order %s: no open line for %s", o.ID, sku)
			}
			o.Lines[i].Shipped = true
		}
		next := StatusShipped
		if slices.ContainsFunc(o.Lines, Line.open) {
			next = StatusPartiallyShipped
		}
		return o.moveTo(next)
	})
}

// Cancel cancels an order before anything has shipped, and refunds it if
// it was paid.
func (s *Service) Cancel(ctx context.Context, id string) error {
	return s.update(ctx, id, func(o *Order) error {
		paid := o.Status == StatusPaid
		if err := o.moveTo(StatusCancelled); err != nil {
			return err
		}
		for i := range o.Lines {
			o.Lines[i].Cancelled = true
		}
		if !paid {
			return nil
		}
		cents := o.Total()
		if err := s.pay.Refund(ctx, o.PaymentID, cents, "order-"+o.ID+"-cancel"); err != nil {
			return fmt.Errorf("cancel order %s: %w", o.ID, err)
		}
		o.RefundedCents += cents
		s.log.Info("order cancelled", "order", o.ID, "refunded", cents)
		return nil
	})
}

// CancelUnshipped cancels the lines of a partly shipped order that the
// warehouse cannot ship, and refunds them. The shipped lines stand, so the
// order is then shipped.
func (s *Service) CancelUnshipped(ctx context.Context, id string) error {
	return s.update(ctx, id, func(o *Order) error {
		if o.Status != StatusPartiallyShipped {
			return &StateError{ID: o.ID, From: o.Status, To: StatusShipped}
		}
		var (
			cents int64
			skus  []string
		)
		for i, l := range o.Lines {
			if !l.open() {
				continue
			}
			o.Lines[i].Cancelled = true
			cents += l.Cents()
			skus = append(skus, l.SKU)
		}
		if err := o.moveTo(StatusShipped); err != nil {
			return err
		}
		key := fmt.Sprintf("order-%s-cancel-%s", o.ID, strings.Join(skus, "+"))
		if err := s.pay.Refund(ctx, o.PaymentID, cents, key); err != nil {
			return fmt.Errorf("cancel unshipped lines of order %s: %w", o.ID, err)
		}
		o.RefundedCents += cents
		s.log.Info("unshipped lines cancelled", "order", o.ID, "skus", skus, "refunded", cents)
		return nil
	})
}
