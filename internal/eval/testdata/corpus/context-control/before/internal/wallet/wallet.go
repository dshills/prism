package wallet

import (
	"errors"
	"sync"
)

// ErrShort is returned when a wallet holds too little.
var ErrShort = errors.New("insufficient balance")

// Wallet is an account balance in cents.
type Wallet struct {
	mu      sync.Mutex
	balance int64
	log     []Entry
}

// Entry is one movement, in cents.
type Entry struct {
	Amount int64
	Note   string
}
