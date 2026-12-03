package export

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Record is one row of the nightly analytics export.
type Record struct {
	ID        string
	AccountID string
	Event     string
	At        time.Time
}

// Sink receives exported records.
type Sink interface {
	Send(ctx context.Context, records []Record) error
}

// Exporter sends records to a sink in batches, since the sink rejects
// requests of more than a few thousand records.
type Exporter struct {
	sink        Sink
	batchSize   int
	maxAttempts int
	backoff     time.Duration
}

// NewExporter returns an exporter that sends to sink batchSize records at a
// time, sending each batch at most maxAttempts times before giving up.
func NewExporter(sink Sink, batchSize, maxAttempts int) (*Exporter, error) {
	if batchSize <= 0 || maxAttempts <= 0 {
		return nil, errors.New("export: batch size and attempts must be positive")
	}
	return &Exporter{sink: sink, batchSize: batchSize, maxAttempts: maxAttempts, backoff: time.Second}, nil
}

// Export sends every record to the sink, in order, one batch at a time.
func (e *Exporter) Export(ctx context.Context, records []Record) error {
	for start := 0; start < len(records); start += e.batchSize {
		batch := records[start : start+e.batchSize]
		if err := e.send(ctx, batch); err != nil {
			return fmt.Errorf("export records %d-%d: %w", start, start+len(batch)-1, err)
		}
	}
	return nil
}

// send sends one batch, retrying failures with a doubling backoff.
func (e *Exporter) send(ctx context.Context, batch []Record) error {
	var err error
	wait := e.backoff
	for attempt := 1; attempt < e.maxAttempts; attempt++ {
		if err = e.sink.Send(ctx, batch); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait *= 2
	}
	return fmt.Errorf("gave up after %d attempts: %w", e.maxAttempts, err)
}
