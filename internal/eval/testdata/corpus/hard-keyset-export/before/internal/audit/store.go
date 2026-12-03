package audit

import (
	"context"
	"database/sql"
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

// Record adds an event to the tenant's log.
func (s *Store) Record(ctx context.Context, e Event) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_events (tenant_id, actor, action, target, created_at) VALUES ($1, $2, $3, $4, $5)`,
		e.TenantID, e.Actor, e.Action, e.Target, s.now().UTC())
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	return nil
}

// List returns a page of the tenant's events, newest first.
func (s *Store) List(ctx context.Context, tenantID string, limit, offset int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, actor, action, target, created_at FROM audit_events
		 WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		tenantID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{TenantID: tenantID}
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.Target, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan audit event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
