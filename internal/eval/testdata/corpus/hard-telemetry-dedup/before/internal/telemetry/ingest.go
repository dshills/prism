package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Reading is one measurement from a device.
type Reading struct {
	DeviceID string    `json:"device_id"`
	Metric   string    `json:"metric"`
	At       time.Time `json:"ts"`
	Value    float64   `json:"value"`
}

// Sink stores readings.
type Sink interface {
	Write(ctx context.Context, rs []Reading) error
}

// Ingester takes readings from devices.
type Ingester struct {
	sink Sink
}

// NewIngester returns an Ingester writing to sink.
func NewIngester(sink Sink) *Ingester {
	return &Ingester{sink: sink}
}

// HandleLive takes a JSON array of readings.
func (in *Ingester) HandleLive(w http.ResponseWriter, r *http.Request) {
	var batch []Reading
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&batch); err != nil {
		http.Error(w, "bad readings", http.StatusBadRequest)
		return
	}
	if err := in.sink.Write(r.Context(), batch); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
