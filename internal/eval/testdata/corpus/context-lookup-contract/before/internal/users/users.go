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

// ByEmail returns the user with the given email address.
func (r *Repo) ByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	err := r.db.QueryRowContext(ctx, `SELECT id, email, admin FROM users WHERE email = $1`, email).
		Scan(&u.ID, &u.Email, &u.Admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading user: %w", err)
	}
	return &u, nil
}
