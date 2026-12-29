package login

import (
	"context"
	"errors"

	"example.com/svc/internal/users"
)

// ErrRefused is the one answer to every failed login, so that it does not
// tell which addresses have accounts.
var ErrRefused = errors.New("login refused")

// Checker verifies a password against the identity service.
type Checker interface {
	Check(ctx context.Context, userID, password string) (bool, error)
}

// Login signs in the user with this email address and password.
func Login(ctx context.Context, repo *users.Repo, pw Checker, email, password string) (*users.User, error) {
	u, err := repo.ByEmail(ctx, email)
	if errors.Is(err, users.ErrNotFound) {
		return nil, ErrRefused
	}
	if err != nil {
		return nil, err
	}
	ok, err := pw.Check(ctx, u.ID, password)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrRefused
	}
	return u, nil
}
