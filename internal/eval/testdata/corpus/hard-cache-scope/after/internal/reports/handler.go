package reports

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

type viewerKey struct{}

// WithViewer returns ctx carrying the signed-in viewer. The auth
// middleware sets it after checking the session.
func WithViewer(ctx context.Context, v Viewer) context.Context {
	return context.WithValue(ctx, viewerKey{}, v)
}

func viewerFrom(ctx context.Context) (Viewer, bool) {
	v, ok := ctx.Value(viewerKey{}).(Viewer)
	return v, ok && v.UserID != "" && v.TenantID != ""
}

// Handler serves rendered dashboards.
type Handler struct {
	svc *Service
	log *slog.Logger
}

// NewHandler returns a Handler for svc.
func NewHandler(svc *Service, log *slog.Logger) *Handler {
	return &Handler{svc: svc, log: log}
}

// Routes registers the handler's routes on mux.
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /dashboards/{id}", h.get)
}

type widgetJSON struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

type dashboardJSON struct {
	ID         string       `json:"id"`
	Title      string       `json:"title"`
	RenderedAt time.Time    `json:"renderedAt"`
	Widgets    []widgetJSON `json:"widgets"`
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	v, ok := viewerFrom(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	d, err := h.svc.Render(r.Context(), v, r.PathValue("id"))
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
		return
	case errors.Is(err, context.Canceled):
		return
	case err != nil:
		h.log.Error("render dashboard", "dashboard", r.PathValue("id"), "tenant", v.TenantID, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	body := dashboardJSON{
		ID:         d.DashboardID,
		Title:      d.Title,
		RenderedAt: d.RenderedAt,
		Widgets:    make([]widgetJSON, 0, len(d.Widgets)),
	}
	for _, rw := range d.Widgets {
		body.Widgets = append(body.Widgets, widgetJSON{
			ID:      rw.ID,
			Title:   rw.Title,
			Columns: rw.Result.Columns,
			Rows:    rw.Result.Rows,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.log.Warn("write dashboard", "dashboard", d.DashboardID, "err", err)
	}
}
