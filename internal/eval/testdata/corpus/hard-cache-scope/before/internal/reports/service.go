package reports

import (
	"context"
	"fmt"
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
	ID      string
	Title   string
	Query   string
	MinRole Role
}

// Dashboard is a tenant's saved set of widgets.
type Dashboard struct {
	ID       string
	TenantID string
	Title    string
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
}

// Service renders dashboards.
type Service struct {
	store Store
}

// NewService returns a Service backed by store.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// Render runs the queries of the dashboard's widgets.
func (s *Service) Render(ctx context.Context, v Viewer, id string) (Rendered, error) {
	d, err := s.store.Dashboard(ctx, v.TenantID, id)
	if err != nil {
		return Rendered{}, err
	}
	out := Rendered{DashboardID: d.ID, Title: d.Title}
	for _, w := range d.Widgets {
		if v.Role < w.MinRole {
			continue
		}
		res, err := s.store.Run(ctx, v.TenantID, w.Query)
		if err != nil {
			return Rendered{}, fmt.Errorf("widget %s: %w", w.ID, err)
		}
		out.Widgets = append(out.Widgets, RenderedWidget{ID: w.ID, Title: w.Title, Result: res})
	}
	return out, nil
}
