package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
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

var metrics = map[string]bool{
	"temp_c":       true,
	"humidity_pct": true,
	"co2_ppm":      true,
	"battery_v":    true,
}

// maxSkew is how far ahead of our clock a device's clock may run.
const maxSkew = 2 * time.Minute

// badReading is a reading the device should not have sent; resending it
// will not help.
type badReading struct{ reason string }

func (e *badReading) Error() string { return "bad reading: " + e.reason }

// Ingester takes readings from devices, live as they are taken or later
// from a device's buffer, and stores each reading once.
type Ingester struct {
	sink   Sink
	dedup  *window
	device func(*http.Request) (string, bool)
	now    func() time.Time
	log    *slog.Logger
}

// NewIngester returns an Ingester writing to sink. device returns the
// authenticated device of a request.
func NewIngester(sink Sink, device func(*http.Request) (string, bool), log *slog.Logger) *Ingester {
	return &Ingester{sink: sink, dedup: newWindow(48 * time.Hour), device: device, now: time.Now, log: log}
}

// HandleLive takes a JSON array of readings.
func (in *Ingester) HandleLive(w http.ResponseWriter, r *http.Request) {
	device, ok := in.device(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var batch []Reading
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&batch); err != nil {
		http.Error(w, "bad readings", http.StatusBadRequest)
		return
	}
	n, err := in.accept(r.Context(), device, batch)
	in.respond(w, device, n, err)
}

// accept stores the readings of the batch not seen before. A batch with a
// bad reading is refused whole.
func (in *Ingester) accept(ctx context.Context, device string, batch []Reading) (int, error) {
	now := in.now()
	for i, rd := range batch {
		if err := validate(rd, device, now); err != nil {
			return 0, fmt.Errorf("reading %d: %w", i, err)
		}
	}
	fresh := in.dedup.claim(batch, now)
	if len(fresh) == 0 {
		return 0, nil
	}
	if err := in.sink.Write(ctx, fresh); err != nil {
		// Unclaim them, so the device's retry is not taken for a duplicate.
		in.dedup.release(fresh)
		return 0, err
	}
	return len(fresh), nil
}

func validate(rd Reading, device string, now time.Time) error {
	switch {
	case rd.DeviceID != device:
		return &badReading{"reading for another device"}
	case !metrics[rd.Metric]:
		return &badReading{fmt.Sprintf("unknown metric %q", rd.Metric)}
	case math.IsNaN(rd.Value) || math.IsInf(rd.Value, 0):
		return &badReading{"value is not a number"}
	case rd.At.IsZero():
		return &badReading{"no time"}
	case rd.At.After(now.Add(maxSkew)):
		return &badReading{"time is in the future"}
	}
	return nil
}

func (in *Ingester) respond(w http.ResponseWriter, device string, n int, err error) {
	var bad *badReading
	switch {
	case errors.As(err, &bad):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		in.log.Error("store readings", "device", device, "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"accepted": n})
	}
}
