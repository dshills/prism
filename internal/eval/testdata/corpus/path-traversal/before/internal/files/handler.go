package files

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
)

// Handler serves the export files a user's reports are written to.
type Handler struct {
	baseDir string
	log     *slog.Logger
}

// NewHandler returns a handler for the files under baseDir.
func NewHandler(baseDir string, log *slog.Logger) *Handler {
	return &Handler{baseDir: baseDir, log: log}
}

// Routes registers the handler's endpoints on mux.
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /exports", h.List)
}

type entry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// List serves GET /exports: the names and sizes of the export files.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	ents, err := os.ReadDir(h.baseDir)
	if err != nil {
		h.log.Error("read exports dir", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	out := []entry{}
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, entry{Name: e.Name(), Size: info.Size()})
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		h.log.Warn("write exports", "err", err)
	}
}
