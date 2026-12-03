// Package signup creates accounts.
package signup

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

// ErrEmailTaken is returned by an AccountCreator for an email in use.
var ErrEmailTaken = errors.New("signup: email already registered")

// Request is a signup form.
type Request struct {
	Email     string `json:"email"`
	Password  string `json:"password"`
	Name      string `json:"name"`
	BirthDate string `json:"birthDate,omitempty"` // YYYY-MM-DD, optional
}

// AccountCreator stores new accounts.
type AccountCreator interface {
	Create(ctx context.Context, req Request) (id string, err error)
}

// Handler serves POST /signup.
type Handler struct {
	Accounts AccountCreator
	Now      func() time.Time
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req.Normalize()
	if err := req.Validate(h.now()); err != nil {
		var invalid *ValidationError
		if errors.As(err, &invalid) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": invalid.Fields})
			return
		}
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	id, err := h.Accounts.Create(r.Context(), req)
	if errors.Is(err, ErrEmailTaken) {
		writeJSON(w, http.StatusConflict, map[string]any{"errors": []FieldError{{
			Field: "email", Code: "taken", Message: "An account with this email already exists.",
		}}})
		return
	}
	if err != nil {
		log.Printf("signup: create account: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}
