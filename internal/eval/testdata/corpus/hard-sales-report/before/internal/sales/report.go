package sales

import (
	"sort"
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

// Totals adds up the orders per product.
func Totals(orders []Order) []ProductTotal {
	by := map[string]*ProductTotal{}
	var out []*ProductTotal
	for _, o := range orders {
		if o.Refunded {
			continue
		}
		t, ok := by[o.SKU]
		if !ok {
			t = &ProductTotal{SKU: o.SKU}
			by[o.SKU] = t
			out = append(out, t)
		}
		t.Units += o.Qty
		t.RevenueCents += int64(o.Qty) * o.UnitCents
	}
	res := make([]ProductTotal, len(out))
	for i, t := range out {
		res[i] = *t
	}
	return res
}

// TopProducts is the n best-selling products by revenue.
func TopProducts(orders []Order, n int) []ProductTotal {
	ts := Totals(orders)
	sort.Slice(ts, func(i, j int) bool { return ts[i].RevenueCents > ts[j].RevenueCents })
	if n < len(ts) {
		ts = ts[:n]
	}
	return ts
}
