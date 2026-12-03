// Package api serves the documents HTTP API.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"example.com/svc/internal/docs"
)

const maxBodyBytes = 1 << 20

// Server serves the documents API.
type Server struct {
	docs *docs.Service
}

// NewServer returns a server with an empty store and a per-owner quota.
func NewServer(quota int64) *Server {
	return &Server{docs: docs.NewService(docs.NewMemStore(), quota, newID)}
}

// Routes returns the API's handler.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /documents", s.handleCreate)
	mux.HandleFunc("GET /documents", s.handleList)
	mux.HandleFunc("GET /documents/{id}", s.handleGet)
	mux.HandleFunc("PUT /documents/{id}", s.handleUpdate)
	mux.HandleFunc("POST /documents/{id}/shares", s.handleShare)
	mux.HandleFunc("DELETE /documents/{id}/shares/{user}", s.handleUnshare)
	mux.HandleFunc("DELETE /documents/{id}", s.handleDelete)
	return mux
}

// userID is the authenticated user, set by the auth middleware.
func userID(r *http.Request) string {
	return r.Header.Get("X-User-ID")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError maps a service error to its HTTP status.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *docs.InvalidError
	switch {
	case errors.As(err, &invalid):
		http.Error(w, invalid.Field+" "+invalid.Reason, http.StatusBadRequest)
	case errors.Is(err, docs.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, docs.ErrForbidden), errors.Is(err, docs.ErrQuota):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, docs.ErrConflict):
		http.Error(w, "version conflict", http.StatusConflict)
	default:
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

// decode reads a JSON request body into v, writing the error response and
// returning false if it cannot.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v)
	if err == nil {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return false
	}
	http.Error(w, "bad request", http.StatusBadRequest)
	return false
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	d, err := s.docs.Create(userID(r), docs.CreateInput{Title: req.Title, Body: req.Body})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	d, err := s.docs.Get(userID(r), r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title   *string `json:"title"`
		Body    *string `json:"body"`
		Version int     `json:"version"`
	}
	if !decode(w, r, &req) {
		return
	}
	d, err := s.docs.Update(userID(r), r.PathValue("id"), docs.UpdateInput{
		Title:   req.Title,
		Body:    req.Body,
		Version: req.Version,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string    `json:"userId"`
		Role   docs.Role `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	d, err := s.docs.Share(userID(r), r.PathValue("id"), req.UserID, req.Role)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleUnshare(w http.ResponseWriter, r *http.Request) {
	d, err := s.docs.Unshare(userID(r), r.PathValue("id"), r.PathValue("user"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.docs.Delete(userID(r), r.PathValue("id")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil {
		limit = 0
	}
	page := s.docs.List(userID(r), r.URL.Query().Get("after"), limit)
	writeJSON(w, http.StatusOK, page)
}
