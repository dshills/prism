package wallet

// record applies an entry. The caller holds w.mu.
func (w *Wallet) record(e Entry) {
	w.balance += e.Amount
	w.log = append(w.log, e)
}

// Cents converts whole dollars.
func Cents(dollars int64) int64 { return dollars * 100 }
