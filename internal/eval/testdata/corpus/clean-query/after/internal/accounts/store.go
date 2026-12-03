package accounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned when no account has the requested ID.
var ErrNotFound = errors.New("account not found")

// ErrInvalidStatus is returned for a status an account cannot have.
var ErrInvalidStatus = errors.New("invalid account status")

var validStatus = map[string]bool{"active": true, "suspended": true, "closed": true}

// maxPage is the most accounts one List call returns.
const maxPage = 500

// Account is a customer account.
type Account struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

// Store reads and writes accounts in Postgres.
type Store struct {
	db *sql.DB
}

// NewStore returns a store backed by db.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Get returns the account with the given ID.
func (s *Store) Get(ctx context.Context, id int64) (Account, error) {
	var a Account
	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, status, created_at FROM accounts WHERE id = $1`, id).
		Scan(&a.ID, &a.Email, &a.Status, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("get account %d: %w", id, err)
	}
	return a, nil
}

// ListByStatus returns up to limit accounts with the given status, newest
// first. A limit outside 1..maxPage is taken as maxPage.
func (s *Store) ListByStatus(ctx context.Context, status string, limit int) ([]Account, error) {
	if !validStatus[status] {
		return nil, ErrInvalidStatus
	}
	if limit <= 0 || limit > maxPage {
		limit = maxPage
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, status, created_at FROM accounts
		 WHERE status = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("list %s accounts: %w", status, err)
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email, &a.Status, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("list %s accounts: %w", status, err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s accounts: %w", status, err)
	}
	return out, nil
}

// SetStatus changes an account's status and records who changed it in the
// audit log, in one transaction.
func (s *Store) SetStatus(ctx context.Context, id int64, status, actor string) error {
	if !validStatus[status] {
		return ErrInvalidStatus
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set status of %d: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE accounts SET status = $1 WHERE id = $2`, status, id)
	if err != nil {
		return fmt.Errorf("set status of %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set status of %d: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO account_audit (account_id, actor, action) VALUES ($1, $2, $3)`,
		id, actor, "status:"+status); err != nil {
		return fmt.Errorf("audit status of %d: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set status of %d: %w", id, err)
	}
	return nil
}
