package orders

// Order is a paid order.
type Order struct {
	ID       string
	ChargeID string
	Total    int64 // whole dollars
	Refunded bool
}
