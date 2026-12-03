package reports

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Role is a user's role in their tenant.
type Role int

const (
	RoleViewer Role = iota
	RoleAnalyst
	RoleAdmin
)

// Viewer is the signed-in user looking at a dashboard.
type Viewer struct {
	UserID   string
	TenantID string
	Role     Role
}

// Widget is one chart on a dashboard.
type Widget struct {
	ID         string
	Title      string
	Query      string
	Position   int
	Hidden     bool
	MinRole    Role
	SharedWith []string
}

// Dashboard is a tenant's saved set of widgets. Version goes up on every
// edit.
type Dashboard struct {
	ID       string
	TenantID string
	Title    string
	Version  int64
	Widgets  []Widget
}

// Result is a widget query's result.
type Result struct {
	Columns []string
	Rows    [][]any
}

// Store loads dashboards and runs widget queries.
type Store interface {
	Dashboard(ctx context.Context, tenantID, id string) (Dashboard, error)
	Run(ctx context.Context, tenantID, query string) (Result, error)
}

// RenderedWidget is a widget with its query result.
type RenderedWidget struct {
	ID     string
	Title  string
	Result Result
}

// Rendered is a dashboard with every widget's result.
type Rendered struct {
	DashboardID string
	Title       string
	Widgets     []RenderedWidget
	RenderedAt  time.Time
}

// ErrNotFound is returned for a dashboard that is not in the viewer's
// tenant.
var ErrNotFound = errors.New("reports: dashboard not found")

// Service renders dashboards. Rendering runs every widget's query against
// the warehouse, so a rendered dashboard is kept for a short while and
// shared by the requests that arrive in that time.
type Service struct {
	store       Store
	cache       *memo[renderKey, Rendered]
	parallelism int
}

// Option configures a Service.
type Option func(*Service)

// WithCache sets how long a rendered dashboard is kept and how many are
// kept at most.
func WithCache(ttl time.Duration, maxEntries int) Option {
	return func(s *Service) { s.cache = newMemo[renderKey, Rendered](ttl, maxEntries) }
}

// WithParallelism sets how many widget queries of one dashboard run at once.
func WithParallelism(n int) Option {
	return func(s *Service) {
		if n > 0 {
			s.parallelism = n
		}
	}
}

// NewService returns a Service backed by store.
func NewService(store Store, opts ...Option) *Service {
	s := &Service{
		store:       store,
		cache:       newMemo[renderKey, Rendered](30*time.Second, 1024),
		parallelism: 4,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// renderKey identifies a rendered dashboard. The version makes an edit
// visible at once instead of after the TTL.
type renderKey struct {
	tenant    string
	dashboard string
	version   int64
}

// Render runs the queries of the dashboard's widgets.
func (s *Service) Render(ctx context.Context, v Viewer, id string) (Rendered, error) {
	d, err := s.store.Dashboard(ctx, v.TenantID, id)
	if err != nil {
		return Rendered{}, err
	}
	if d.TenantID != v.TenantID {
		return Rendered{}, ErrNotFound
	}
	key := renderKey{tenant: d.TenantID, dashboard: d.ID, version: d.Version}
	return s.cache.Do(ctx, key, func(ctx context.Context) (Rendered, error) {
		return s.render(ctx, v, d)
	})
}

// render runs the widget queries, at most s.parallelism at a time, and
// fails if any of them fails.
func (s *Service) render(ctx context.Context, v Viewer, d Dashboard) (Rendered, error) {
	widgets := visibleWidgets(d.Widgets, v)
	out := Rendered{
		DashboardID: d.ID,
		Title:       d.Title,
		Widgets:     make([]RenderedWidget, len(widgets)),
		RenderedAt:  time.Now(),
	}
	sem := make(chan struct{}, s.parallelism)
	errs := make([]error, len(widgets))
	var wg sync.WaitGroup
	for i, w := range widgets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			res, err := s.store.Run(ctx, d.TenantID, w.Query)
			if err != nil {
				errs[i] = fmt.Errorf("widget %s: %w", w.ID, err)
				return
			}
			out.Widgets[i] = RenderedWidget{ID: w.ID, Title: w.Title, Result: res}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return Rendered{}, err
	}
	return out, nil
}
