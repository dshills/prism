package audit

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Handler serves a tenant's audit log: one page at a time for the UI, or
// the whole log as NDJSON for the SIEM export job.
type Handler struct {
	store  *Store
	log    *slog.Logger
	tenant func(*http.Request) (string, bool)
}

// NewHandler returns a Handler; tenant reads the signed-in tenant from a
// request.
func NewHandler(store *Store, log *slog.Logger, tenant func(*http.Request) (string, bool)) *Handler {
	return &Handler{store: store, log: log, tenant: tenant}
}

// Routes registers the handler's routes on mux.
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /audit/events", h.list)
	mux.HandleFunc("GET /audit/export", h.export)
}

type eventJSON struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	CreatedAt time.Time `json:"createdAt"`
}

type listResponse struct {
	Events     []eventJSON `json:"events"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

func toJSON(e Event) eventJSON {
	return eventJSON{ID: e.ID, Actor: e.Actor, Action: e.Action, Target: e.Target, CreatedAt: e.CreatedAt}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	tenant, ok := h.tenant(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	limit := 0
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			http.Error(w, "limit must be a positive integer", http.StatusBadRequest)
			return
		}
		limit = n
	}
	var after *Cursor
	if s := q.Get("cursor"); s != "" {
		c, err := DecodeCursor(s)
		if err != nil {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
		after = c
	}

	page, err := h.store.Page(r.Context(), tenant, after, limit)
	if err != nil {
		h.log.Error("list audit events", "tenant", tenant, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	resp := listResponse{Events: make([]eventJSON, 0, len(page.Events))}
	for _, e := range page.Events {
		resp.Events = append(resp.Events, toJSON(e))
	}
	if page.Next != nil {
		resp.NextCursor = page.Next.Encode()
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		h.log.Warn("write audit events", "tenant", tenant, "err", err)
	}
}

// export streams every event of the tenant's log, oldest first, one JSON
// object per line.
func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	tenant, ok := h.tenant(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx := r.Context()
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	started := false
	n := 0

	var after *Cursor
	for {
		page, err := h.store.Page(ctx, tenant, after, maxPageSize)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			h.log.Error("export audit events", "tenant", tenant, "written", n, "err", err)
			if !started {
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
			// Once the body has started the status is sent; ending the
			// stream early is all that is left, and the job retries.
			return
		}
		if !started {
			w.Header().Set("Content-Type", "application/x-ndjson")
			started = true
		}
		for _, e := range page.Events {
			if err := enc.Encode(toJSON(e)); err != nil {
				h.log.Warn("write audit export", "tenant", tenant, "written", n, "err", err)
				return
			}
			n++
		}
		if flusher != nil {
			flusher.Flush()
		}
		if page.Next == nil {
			return
		}
		after = page.Next
	}
}
