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
	// ErrInsufficientFunds is returned when a debit would take an account
	// past its overdraft limit.
	ErrInsufficientFunds = errors.New("wallet: insufficient funds")
	// ErrDuplicate is returned for a ledger reference the account has
	// already used (references are unique per account), so a retried
	// request does not move money twice.
	ErrDuplicate = errors.New("wallet: duplicate reference")
	// ErrSameAccount is returned for a transfer from an account to itself.
	ErrSameAccount = errors.New("wallet: transfer to the same account")
)

// Store keeps balances, in cents.
type Store struct {
	db *sql.DB
}

// New returns a store over db.
func New(db *sql.DB) *Store {
	return &Store{db: db}
}

// queryer is a *sql.DB or a *sql.Tx.
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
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

// lockBalance reads an account's balance and overdraft limit, locking the
// row until the transaction q belongs to ends.
func lockBalance(ctx context.Context, q queryer, accountID string) (balance, limit int64, err error) {
	err = q.QueryRowContext(ctx,
		`SELECT balance, overdraft_limit FROM accounts WHERE id = $1 FOR UPDATE`, accountID).Scan(&balance, &limit)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNoAccount
	}
	return balance, limit, err
}

// record adds a ledger entry, reporting a reused reference as ErrDuplicate.
func record(ctx context.Context, tx *sql.Tx, accountID string, amount int64, ref string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO ledger (account_id, amount, ref) VALUES ($1, $2, $3)`, accountID, amount, ref)
	if isUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

// isUniqueViolation reports whether err is Postgres's unique_violation.
func isUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	return errors.As(err, &pgErr) && pgErr.SQLState() == "23505"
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
	if err := record(ctx, tx, accountID, amount, ref); err != nil {
		return fmt.Errorf("wallet: deposit: %w", err)
	}
	return tx.Commit()
}

// Withdraw takes amount from an account, which may go negative down to its
// overdraft limit but no further.
func (s *Store) Withdraw(ctx context.Context, accountID string, amount int64, ref string) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	balance, limit, err := lockBalance(ctx, s.db, accountID)
	if err != nil {
		return fmt.Errorf("wallet: withdraw: %w", err)
	}
	if balance-amount < -limit {
		return ErrInsufficientFunds
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE accounts SET balance = balance - $1 WHERE id = $2`, amount, accountID); err != nil {
		return fmt.Errorf("wallet: withdraw: %w", err)
	}
	if err := record(ctx, tx, accountID, -amount, ref); err != nil {
		return fmt.Errorf("wallet: withdraw: %w", err)
	}
	return tx.Commit()
}

// Transfer moves amount between two accounts. The source may go negative
// down to its overdraft limit but no further.
func (s *Store) Transfer(ctx context.Context, from, to string, amount int64, ref string) error {
	if amount <= 0 {
		return ErrInvalidAmount
	}
	if from == to {
		return ErrSameAccount
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock both rows in ID order, so that two opposite transfers cannot
	// deadlock each holding one row.
	first, second := from, to
	if second < first {
		first, second = second, first
	}
	var fromBalance, fromLimit int64
	for _, id := range []string{first, second} {
		balance, limit, err := lockBalance(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("wallet: transfer: %s: %w", id, err)
		}
		if id == from {
			fromBalance, fromLimit = balance, limit
		}
	}
	if fromBalance-amount < -fromLimit {
		return ErrInsufficientFunds
	}
	for _, step := range []struct {
		id     string
		amount int64
	}{{from, -amount}, {to, amount}} {
		if _, err := tx.ExecContext(ctx,
			`UPDATE accounts SET balance = balance + $1 WHERE id = $2`, step.amount, step.id); err != nil {
			return fmt.Errorf("wallet: transfer: %w", err)
		}
		if err := record(ctx, tx, step.id, step.amount, ref); err != nil {
			return fmt.Errorf("wallet: transfer: %w", err)
		}
	}
	return tx.Commit()
}
