package sales

import (
	"cmp"
	"slices"
	"strings"
)

// rankByRevenue orders products by revenue, highest first. Ties go to the
// product that sold more units, then by SKU, so every run ranks alike.
func rankByRevenue(ts []ProductTotal) []ProductTotal {
	slices.SortFunc(ts, func(a, b ProductTotal) int {
		if c := cmp.Compare(b.RevenueCents, a.RevenueCents); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Units, a.Units); c != 0 {
			return c
		}
		return strings.Compare(a.SKU, b.SKU)
	})
	return ts
}

// TopProducts is the n best-selling products by revenue.
func TopProducts(orders []Order, n int) []ProductTotal {
	ranked := rankByRevenue(Totals(orders))
	return ranked[:min(max(n, 0), len(ranked))]
}
