package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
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
// API, reshaping the data of the event types that have a mapping.
type Relay struct {
	client     *http.Client
	downstream string
	mappings   map[string]Mapping
	log        *slog.Logger
}

// New returns a Relay forwarding to downstream. mappings is keyed by event
// type.
func New(downstream string, mappings map[string]Mapping, log *slog.Logger) *Relay {
	return &Relay{client: &http.Client{}, downstream: downstream, mappings: mappings, log: log}
}

func (rl *Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(body) > maxBody {
		http.Error(w, "event too large", http.StatusRequestEntityTooLarge)
		return
	}
	var env Envelope
	if err := json.Unmarshal(body, &env); err != nil || env.ID == 0 || env.Type == "" {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	log := rl.log.With("event", env.ID, "type", env.Type, "account", env.AccountID, "order", orderRef(env.Data))

	out, err := rl.reshape(env.Type, body)
	if err != nil {
		// The partner retries anything but a 4xx, and a retry would fail
		// the same way.
		log.Warn("reshape event", "err", err)
		http.Error(w, "unprocessable event", http.StatusUnprocessableEntity)
		return
	}
	if err := rl.forward(r.Context(), env.ID, out); err != nil {
		log.Error("forward event", "err", err)
		http.Error(w, "downstream unavailable", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// orderRef is the order an event is about, for the logs, or 0.
func orderRef(data json.RawMessage) int64 {
	var ref struct {
		OrderID int64 `json:"order_id"`
	}
	if err := json.Unmarshal(data, &ref); err != nil {
		return 0
	}
	return ref.OrderID
}

// reshape returns the body to forward. The envelope is kept field for
// field; only its data is reshaped, and only for event types with a
// mapping.
func (rl *Relay) reshape(eventType string, body []byte) ([]byte, error) {
	m, ok := rl.mappings[eventType]
	if !ok {
		return body, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, err
	}
	data, err := m.Apply(env["data"])
	if err != nil {
		return nil, err
	}
	env["data"] = data
	return json.Marshal(env)
}

func (rl *Relay) forward(ctx context.Context, eventID int64, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rl.downstream, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The partner redelivers events; the fulfilment API drops a delivery
	// it has seen.
	req.Header.Set("Idempotency-Key", "partner-"+strconv.FormatInt(eventID, 10))
	resp, err := rl.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("downstream: %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
