package wallet

import "fmt"

// maxDollars is the most one movement may be.
const maxDollars = 1_000_000

// Spend takes dollars out of the wallet, or returns ErrShort and leaves it as
// it is.
func (w *Wallet) Spend(dollars int64, note string) error {
	if dollars <= 0 || dollars > maxDollars {
		return fmt.Errorf("spend: %d is not between 1 and %d", dollars, maxDollars)
	}
	amount := Cents(dollars)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.balance < amount {
		return ErrShort
	}
	w.record(Entry{Amount: -amount, Note: note})
	return nil
}

// Deposit adds dollars to the wallet.
func (w *Wallet) Deposit(dollars int64, note string) error {
	if dollars <= 0 || dollars > maxDollars {
		return fmt.Errorf("deposit: %d is not between 1 and %d", dollars, maxDollars)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.record(Entry{Amount: Cents(dollars), Note: note})
	return nil
}
