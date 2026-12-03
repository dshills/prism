// Package wallet keeps customer balances in Postgres. Every change to a
// balance is recorded in the ledger in the same transaction.
package wallet

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	// ErrNoAccount is returned for an account that does not exist.
	ErrNoAccount = errors.New("wallet: no such account")
	// ErrInvalidAmount is returned for an amount that is not positive.
	ErrInvalidAmount = errors.New("wallet: amount must be positive")
)

// Store keeps balances, in cents.
type Store struct {
	db *sql.DB
}

// New returns a store over db.
func New(db *sql.DB) *Store {
	return &Store{db: db}
}

// Balance is an account's balance in cents.
func (s *Store) Balance(ctx context.Context, accountID string) (int64, error) {
	var balance int64
	err := s.db.QueryRowContext(ctx, `SELECT balance FROM accounts WHERE id = $1`, accountID).Scan(&balance)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoAccount
	}
	return balance, err
}

// Deposit adds amount to an account.
func (s *Store) Deposit(ctx context.Context, accountID string, amount int64, ref string) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE accounts SET balance = balance + $1 WHERE id = $2`, amount, accountID)
	if err != nil {
		return fmt.Errorf("wallet: deposit: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoAccount
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO ledger (account_id, amount, ref) VALUES ($1, $2, $3)`, accountID, amount, ref); err != nil {
		return fmt.Errorf("wallet: deposit: %w", err)
	}
	return tx.Commit()
}
