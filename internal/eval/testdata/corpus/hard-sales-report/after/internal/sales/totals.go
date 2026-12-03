package sales

import (
	"slices"
	"strings"
	"time"
)

// Order is one order line.
type Order struct {
	SKU       string
	Qty       int
	UnitCents int64
	PlacedAt  time.Time
	Refunded  bool
}

// ProductTotal is what one product sold.
type ProductTotal struct {
	SKU          string
	Units        int
	RevenueCents int64
}

// Totals adds up the orders per product, in SKU order. Refunded orders do
// not count.
func Totals(orders []Order) []ProductTotal {
	by := map[string]*ProductTotal{}
	for _, o := range orders {
		if o.Refunded {
			continue
		}
		t, ok := by[o.SKU]
		if !ok {
			t = &ProductTotal{SKU: o.SKU}
			by[o.SKU] = t
		}
		t.Units += o.Qty
		t.RevenueCents += int64(o.Qty) * o.UnitCents
	}
	out := make([]ProductTotal, 0, len(by))
	for _, t := range by {
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b ProductTotal) int { return strings.Compare(a.SKU, b.SKU) })
	return out
}

// Change is how a product's revenue moved from the week before.
type Change struct {
	// Pct is the change in percent. It is 0 when New.
	Pct float64
	// New is set for a product that sold nothing the week before.
	New bool
}

// weekOverWeek returns the change of each product in cur from prev, in
// cur's order.
func weekOverWeek(cur, prev []ProductTotal) []Change {
	before := make(map[string]int64, len(prev))
	for _, p := range prev {
		before[p.SKU] = p.RevenueCents
	}
	out := make([]Change, len(cur))
	for i, c := range cur {
		b := before[c.SKU]
		if b == 0 {
			out[i] = Change{New: true}
			continue
		}
		out[i] = Change{Pct: float64(c.RevenueCents-b) / float64(b) * 100}
	}
	return out
}

// splitWeeks splits orders into the week starting at weekStart and the
// week before it. Weeks are calendar weeks in weekStart's location, so a
// week with a clock change is 167 or 169 hours long.
func splitWeeks(orders []Order, weekStart time.Time) (cur, prev []Order) {
	weekEnd := weekStart.AddDate(0, 0, 7)
	prevStart := weekStart.AddDate(0, 0, -7)
	for _, o := range orders {
		switch {
		case !o.PlacedAt.Before(weekStart) && o.PlacedAt.Before(weekEnd):
			cur = append(cur, o)
		case !o.PlacedAt.Before(prevStart) && o.PlacedAt.Before(weekStart):
			prev = append(prev, o)
		}
	}
	return cur, prev
}
