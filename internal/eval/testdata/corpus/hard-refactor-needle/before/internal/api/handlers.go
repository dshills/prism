// Package api serves the documents HTTP API.
package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"example.com/svc/internal/docs"
)

const (
	maxBodyBytes = 1 << 20
	maxPageSize  = 100
)

// Server serves the documents API.
type Server struct {
	store *docs.MemStore
	quota int64 // bytes of document body per owner
	now   func() time.Time
}

// NewServer returns a server with an empty store and a per-owner quota.
func NewServer(quota int64) *Server {
	return &Server{store: docs.NewMemStore(), quota: quota, now: time.Now}
}

// Routes returns the API's handler.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /documents", s.handleCreate)
	mux.HandleFunc("GET /documents", s.handleList)
	mux.HandleFunc("GET /documents/{id}", s.handleGet)
	mux.HandleFunc("PUT /documents/{id}", s.handleUpdate)
	mux.HandleFunc("POST /documents/{id}/shares", s.handleShare)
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

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func canView(d *docs.Document, user string) bool {
	_, shared := d.Shares[user]
	return d.OwnerID == user || shared
}

func canEdit(d *docs.Document, user string) bool {
	return d.OwnerID == user || d.Shares[user] == "editor"
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	user := userID(r)
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Title == "" {
		http.Error(w, "title is required", http.StatusBadRequest)
		return
	}
	if s.store.Usage(user)+int64(len(req.Body)) > s.quota {
		http.Error(w, "storage quota exceeded", http.StatusForbidden)
		return
	}
	d := &docs.Document{ID: newID(), OwnerID: user, Title: req.Title, Body: req.Body, Version: 1, UpdatedAt: s.now()}
	if err := s.store.Put(d); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.Get(r.PathValue("id"))
	if err != nil || !canView(d, userID(r)) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	user := userID(r)
	d, err := s.store.Get(r.PathValue("id"))
	if err != nil || !canView(d, user) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !canEdit(d, user) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req struct {
		Title   *string `json:"title"`
		Body    *string `json:"body"`
		Version int     `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Version != d.Version {
		http.Error(w, "version conflict", http.StatusConflict)
		return
	}
	if req.Body != nil {
		grow := int64(len(*req.Body) - len(d.Body))
		if grow > 0 && s.store.Usage(d.OwnerID)+grow > s.quota {
			http.Error(w, "storage quota exceeded", http.StatusForbidden)
			return
		}
		d.Body = *req.Body
	}
	if req.Title != nil {
		d.Title = *req.Title
	}
	d.Version++
	d.UpdatedAt = s.now()
	if err := s.store.Put(d); err != nil {
		http.Error(w, "version conflict", http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	user := userID(r)
	d, err := s.store.Get(r.PathValue("id"))
	if err != nil || !canView(d, user) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if d.OwnerID != user {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req struct {
		UserID string `json:"userId"`
		Role   string `json:"role"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Role != "viewer" && req.Role != "editor" {
		http.Error(w, "role must be viewer or editor", http.StatusBadRequest)
		return
	}
	if req.UserID == "" || req.UserID == d.OwnerID {
		http.Error(w, "invalid user", http.StatusBadRequest)
		return
	}
	if d.Shares == nil {
		d.Shares = make(map[string]string)
	}
	d.Shares[req.UserID] = req.Role
	d.Version++
	d.UpdatedAt = s.now()
	if err := s.store.Put(d); err != nil {
		http.Error(w, "version conflict", http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	user := userID(r)
	d, err := s.store.Get(r.PathValue("id"))
	if err != nil || !canView(d, user) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if d.OwnerID != user {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.store.Remove(d.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 || limit > maxPageSize {
		limit = maxPageSize
	}
	after := r.URL.Query().Get("after")
	all := s.store.VisibleTo(userID(r))
	page := make([]*docs.Document, 0, limit)
	for _, d := range all {
		if d.ID <= after {
			continue
		}
		if len(page) == limit {
			break
		}
		page = append(page, d)
	}
	resp := struct {
		Documents []*docs.Document `json:"documents"`
		Next      string           `json:"next,omitempty"`
	}{Documents: page}
	if len(page) == limit && len(all) > 0 && page[len(page)-1].ID != all[len(all)-1].ID {
		resp.Next = page[len(page)-1].ID
	}
	writeJSON(w, http.StatusOK, resp)
}
