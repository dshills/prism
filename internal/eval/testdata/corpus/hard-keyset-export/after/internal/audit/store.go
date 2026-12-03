package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Event is one entry in a tenant's audit log.
type Event struct {
	ID        int64
	TenantID  string
	Actor     string
	Action    string
	Target    string
	CreatedAt time.Time
}

// Store keeps audit events in Postgres.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore returns a Store using db.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db, now: time.Now}
}

const (
	defaultPageSize = 100
	maxPageSize     = 1000
)

// ErrEmptyBatch is returned by RecordBatch when there is nothing to record.
var ErrEmptyBatch = errors.New("audit: empty batch")

// Record adds an event to the tenant's log.
func (s *Store) Record(ctx context.Context, e Event) error {
	return s.RecordBatch(ctx, e.TenantID, []Event{e})
}

// RecordBatch adds the events one request caused, all or none of them.
func (s *Store) RecordBatch(ctx context.Context, tenantID string, events []Event) (err error) {
	if len(events) == 0 {
		return ErrEmptyBatch
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record audit events: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO audit_events (tenant_id, actor, action, target, created_at) VALUES ($1, $2, $3, $4, $5)`)
	if err != nil {
		return fmt.Errorf("record audit events: %w", err)
	}
	defer stmt.Close()

	at := s.now().UTC()
	for _, e := range events {
		if _, err := stmt.ExecContext(ctx, tenantID, e.Actor, e.Action, e.Target, at); err != nil {
			return fmt.Errorf("record audit event %s: %w", e.Action, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record audit events: %w", err)
	}
	return nil
}

// Page is part of a tenant's log, oldest first. Next is where the next page
// starts, nil on the last page.
type Page struct {
	Events []Event
	Next   *Cursor
}

const pageFirstSQL = `
SELECT id, actor, action, target, created_at
FROM audit_events
WHERE tenant_id = $1
ORDER BY created_at
LIMIT $2`

const pageAfterSQL = `
SELECT id, actor, action, target, created_at
FROM audit_events
WHERE tenant_id = $1 AND created_at > $2
ORDER BY created_at
LIMIT $3`

// Page returns up to limit of the tenant's events after the cursor, or from
// the start when after is nil.
func (s *Store) Page(ctx context.Context, tenantID string, after *Cursor, limit int) (Page, error) {
	limit = clampPageSize(limit)
	var (
		rows *sql.Rows
		err  error
	)
	// One row more than the page shows whether there is another page.
	if after == nil {
		rows, err = s.db.QueryContext(ctx, pageFirstSQL, tenantID, limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx, pageAfterSQL, tenantID, after.CreatedAt, limit+1)
	}
	if err != nil {
		return Page{}, fmt.Errorf("page audit events: %w", err)
	}
	events, err := scanEvents(rows, tenantID)
	if err != nil {
		return Page{}, err
	}

	p := Page{Events: events}
	if len(events) > limit {
		p.Events = events[:limit]
		last := p.Events[limit-1]
		p.Next = &Cursor{CreatedAt: last.CreatedAt}
	}
	return p, nil
}

func scanEvents(rows *sql.Rows, tenantID string) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{TenantID: tenantID}
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.Target, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan audit event: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("page audit events: %w", err)
	}
	return out, nil
}

func clampPageSize(n int) int {
	switch {
	case n <= 0:
		return defaultPageSize
	case n > maxPageSize:
		return maxPageSize
	default:
		return n
	}
}
