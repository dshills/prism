package export

import (
	"context"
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

// Exporter sends records to a sink.
type Exporter struct {
	sink Sink
}

// NewExporter returns an exporter that sends to sink.
func NewExporter(sink Sink) *Exporter {
	return &Exporter{sink: sink}
}

// Export sends every record to the sink.
func (e *Exporter) Export(ctx context.Context, records []Record) error {
	if len(records) == 0 {
		return nil
	}
	if err := e.sink.Send(ctx, records); err != nil {
		return fmt.Errorf("export %d records: %w", len(records), err)
	}
	return nil
}
