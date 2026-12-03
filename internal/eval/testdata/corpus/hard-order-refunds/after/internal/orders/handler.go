package orders

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

// ErrNotFound is returned by Repo.Get for an order that does not exist.
var ErrNotFound = errors.New("orders: not found")

// Handler is the back-office API for orders. Its routes are behind the
// staff auth middleware.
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
	mux.HandleFunc("POST /orders/{id}/shipments", h.ship)
	mux.HandleFunc("POST /orders/{id}/cancel", h.cancel)
	mux.HandleFunc("POST /orders/{id}/cancel-unshipped", h.cancelUnshipped)
	mux.HandleFunc("POST /orders/{id}/returns", h.refund)
}

func (h *Handler) ship(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SKUs []string `json:"skus"`
	}
	if err := decode(r.Body, &body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.reply(w, r, h.svc.ShipLines(r.Context(), r.PathValue("id"), body.SKUs))
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	h.reply(w, r, h.svc.Cancel(r.Context(), r.PathValue("id")))
}

func (h *Handler) cancelUnshipped(w http.ResponseWriter, r *http.Request) {
	h.reply(w, r, h.svc.CancelUnshipped(r.Context(), r.PathValue("id")))
}

func (h *Handler) refund(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RMA string `json:"rma"`
	}
	if err := decode(r.Body, &body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	h.reply(w, r, h.svc.RefundReturn(r.Context(), r.PathValue("id"), body.RMA))
}

func decode(body io.Reader, v any) error {
	dec := json.NewDecoder(io.LimitReader(body, 64<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// reply maps a service result to a status. A conflict is a 409 the client
// retries; a state error is a 409 it does not.
func (h *Handler) reply(w http.ResponseWriter, r *http.Request, err error) {
	var se *StateError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrNotFound):
		http.Error(w, "no such order", http.StatusNotFound)
	case errors.As(err, &se):
		http.Error(w, se.Error(), http.StatusConflict)
	case errors.Is(err, ErrConflict):
		w.Header().Set("Retry-After", "1")
		http.Error(w, "order changed, retry", http.StatusConflict)
	default:
		h.log.Error("order action", "path", r.URL.Path, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
