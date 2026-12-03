package orders

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

var rmaPattern = regexp.MustCompile(`^RMA-[0-9]{6,10}$`)

// RefundReturn refunds a shipped order once the warehouse has received
// the customer's return, identified by its RMA number.
func (s *Service) RefundReturn(ctx context.Context, id, rma string) error {
	if !rmaPattern.MatchString(rma) {
		return errors.New("refund: bad RMA number")
	}
	return s.update(ctx, id, func(o *Order) error {
		if err := o.moveTo(StatusRefunded); err != nil {
			return err
		}
		cents := o.Total()
		if cents <= 0 {
			return nil
		}
		if err := s.pay.Refund(ctx, o.PaymentID, cents, "order-"+o.ID+"-return-"+rma); err != nil {
			return fmt.Errorf("refund order %s: %w", o.ID, err)
		}
		o.RefundedCents += cents
		s.log.Info("order refunded", "order", o.ID, "rma", rma, "refunded", cents, "refunded_total", o.RefundedCents)
		return nil
	})
}
