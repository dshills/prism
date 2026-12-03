package orders

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
)

// Handler serves the orders API.
type Handler struct {
	store *Store
	log   *slog.Logger
}

// NewHandler returns a handler reading from store.
func NewHandler(store *Store, log *slog.Logger) *Handler {
	return &Handler{store: store, log: log}
}

// Routes registers the handler's endpoints on mux.
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /customers/{customerID}/orders", h.List)
}

// List serves GET /customers/{customerID}/orders?status=...
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	customerID, err := strconv.ParseInt(r.PathValue("customerID"), 10, 64)
	if err != nil || customerID <= 0 {
		http.Error(w, "invalid customer id", http.StatusBadRequest)
		return
	}
	orders, err := h.store.ListForCustomer(r.Context(), customerID, r.URL.Query().Get("status"))
	if err != nil {
		h.log.Error("list orders", "customer", customerID, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if orders == nil {
		orders = []Order{}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(orders); err != nil {
		h.log.Warn("write orders", "err", err)
	}
}
