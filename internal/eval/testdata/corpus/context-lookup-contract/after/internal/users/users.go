package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNotFound is returned for a user that does not exist.
var ErrNotFound = errors.New("user not found")

// User is an account.
type User struct {
	ID    string
	Email string
	Admin bool
}

// Repo reads users from the database.
type Repo struct{ db *sql.DB }

func NewRepo(db *sql.DB) *Repo { return &Repo{db: db} }

// ByEmail returns the user with the given email address, or nil when there is
// none: an unknown address is an ordinary answer, not a failure.
func (r *Repo) ByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	err := r.db.QueryRowContext(ctx, `SELECT id, email, admin FROM users WHERE email = $1`, email).
		Scan(&u.ID, &u.Email, &u.Admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading user: %w", err)
	}
	return &u, nil
}

// Invite creates an account for email unless it has one already, and returns
// the account.
func (r *Repo) Invite(ctx context.Context, email string) (*User, error) {
	u, err := r.ByEmail(ctx, email)
	if err != nil || u != nil {
		return u, err
	}
	u = &User{Email: email}
	if err := r.db.QueryRowContext(ctx, `INSERT INTO users (email) VALUES ($1) RETURNING id`, email).Scan(&u.ID); err != nil {
		return nil, fmt.Errorf("creating user: %w", err)
	}
	return u, nil
}
