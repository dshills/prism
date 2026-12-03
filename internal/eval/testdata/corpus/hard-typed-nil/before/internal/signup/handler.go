// Package signup creates accounts.
package signup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// ErrEmailTaken is returned by an AccountCreator for an email in use.
var ErrEmailTaken = errors.New("signup: email already registered")

// Request is a signup form.
type Request struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

// AccountCreator stores new accounts.
type AccountCreator interface {
	Create(ctx context.Context, req Request) (id string, err error)
}

// Handler serves POST /signup.
type Handler struct {
	Accounts AccountCreator
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !strings.Contains(req.Email, "@") {
		http.Error(w, "invalid email", http.StatusUnprocessableEntity)
		return
	}
	if len(req.Password) < 8 {
		http.Error(w, "password too short", http.StatusUnprocessableEntity)
		return
	}
	id, err := h.Accounts.Create(r.Context(), req)
	if errors.Is(err, ErrEmailTaken) {
		http.Error(w, "email already registered", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
}
