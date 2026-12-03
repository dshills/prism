package upload

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

const (
	chunkSize      = 8 << 20  // 8 MiB
	maxUploadBytes = 50 << 30 // 50 GiB
)

// ErrNotFound is returned by a Store for an unknown upload ID.
var ErrNotFound = errors.New("upload not found")

// Manifest describes a chunked upload: the client sends ChunkCount chunks
// of ChunkSize bytes (the last one may be shorter), then completes it.
type Manifest struct {
	UploadID   string `json:"uploadId"`
	Size       int64  `json:"size"`
	ChunkSize  int32  `json:"chunkSize"`
	ChunkCount int32  `json:"chunkCount"`
	Received   int32  `json:"received"`
}

// Store persists upload manifests.
type Store interface {
	Manifest(ctx context.Context, id string) (Manifest, error)
	SaveManifest(ctx context.Context, m Manifest) error
}

// Handler serves the uploads API.
type Handler struct {
	store Store
	newID func() string
	log   *slog.Logger
}

// NewHandler returns a handler over store; newID names new uploads.
func NewHandler(store Store, newID func() string, log *slog.Logger) *Handler {
	return &Handler{store: store, newID: newID, log: log}
}

// Begin serves POST /uploads: it takes the size of the file the client is
// about to send and returns the manifest the chunks are sent against.
func (h *Handler) Begin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Size int64 `json:"size"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Size <= 0 {
		http.Error(w, "size must be positive", http.StatusBadRequest)
		return
	}
	if req.Size > maxUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	m := Manifest{
		UploadID:   h.newID(),
		Size:       req.Size,
		ChunkSize:  chunkSize,
		ChunkCount: chunkCount(req.Size),
	}
	if err := h.store.SaveManifest(r.Context(), m); err != nil {
		h.log.Error("save manifest", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

// chunkCount is how many chunks a file of size bytes is sent in.
func chunkCount(size int64) int32 {
	return (int32(size) + chunkSize - 1) / chunkSize
}

// Status serves GET /uploads/{id}.
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.Manifest(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		h.log.Error("load manifest", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
