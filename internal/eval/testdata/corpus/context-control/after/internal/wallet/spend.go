package wallet

import "fmt"

// Spend takes dollars out of the wallet, or returns ErrShort and leaves it as
// it is.
func (w *Wallet) Spend(dollars int64, note string) error {
	if dollars <= 0 {
		return fmt.Errorf("spend: %d is not a positive amount", dollars)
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
	if dollars <= 0 {
		return fmt.Errorf("deposit: %d is not a positive amount", dollars)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.record(Entry{Amount: Cents(dollars), Note: note})
	return nil
}
