package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const maxBody = 1 << 20

// Envelope is an event as the commerce partner delivers it.
type Envelope struct {
	ID        int64           `json:"id"`
	Type      string          `json:"type"`
	AccountID int64           `json:"account_id"`
	Data      json.RawMessage `json:"data"`
}

// Relay receives the partner's events and forwards them to the fulfilment
// API.
type Relay struct {
	client     *http.Client
	downstream string
	log        *slog.Logger
}

// New returns a Relay forwarding to downstream.
func New(downstream string, log *slog.Logger) *Relay {
	return &Relay{client: &http.Client{}, downstream: downstream, log: log}
}

func (rl *Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var env Envelope
	if err := json.Unmarshal(body, &env); err != nil || env.ID == 0 || env.Type == "" {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	if err := rl.forward(r.Context(), body); err != nil {
		rl.log.Error("forward event", "event", env.ID, "err", err)
		http.Error(w, "downstream unavailable", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (rl *Relay) forward(ctx context.Context, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rl.downstream, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := rl.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("downstream: %s", resp.Status)
	}
	return nil
}
