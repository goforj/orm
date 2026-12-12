// Package dashboard models a dashboard without importing GORM.
package dashboard

import "github.com/goforj/orm/native"

// Monitor mirrors the application layout, including unused navigation fields.
type Monitor struct {
	ID         int64
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
	Checks     []Check
	Notes      []Note
}

// Status replaces the previous status even when empty.
type Status struct{ LastStatus string }

// Assignments preserves explicit zero values.
func (s Status) Assignments() ([]string, []any) { return []string{"last_status"}, []any{s.LastStatus} }

var monitors = native.Model[Monitor]{
	Name: "monitors", Columns: []string{"id", "name", "enabled", "last_status", "owner_id"},
	ID: func(m *Monitor) *int64 { return &m.ID },
	Bind: func(m *Monitor, a []any) {
		a[0], a[1], a[2], a[3], a[4] = &m.ID, &m.Name, &m.Enabled, &m.LastStatus, &m.OwnerID
	},
	Values: func(m *Monitor, a []any) { a[0], a[1], a[2], a[3] = m.Name, m.Enabled, m.LastStatus, m.OwnerID },
}

// MonitorQuery keeps model-specific relationship names at the call site.
type MonitorQuery struct{ native.Query[Monitor] }

// Query binds a monitor to the caller's session.
func (Monitor) Query(db native.DB) MonitorQuery { return MonitorQuery{monitors.Query(db)} }

// WithChecks batches history and nested paths on the same shard.
func (q MonitorQuery) WithChecks(paths ...native.Load[Check]) MonitorQuery {
	path := native.Many(&monitors, &checks, "monitor_id",
		func(c *Check) int64 { return c.MonitorID },
		func(m *Monitor, c []Check) { m.Checks = c },
		func(r native.Query[Check]) native.Query[Check] { return r.With(paths...) },
	)
	return MonitorQuery{q.With(path)}
}

// Where preserves the generated relationship methods after filtering.
func (q MonitorQuery) Where(expr string, args ...any) MonitorQuery {
	return MonitorQuery{q.Query.Where(expr, args...)}
}

// Limit preserves the generated relationship methods on a bounded page.
func (q MonitorQuery) Limit(n int) MonitorQuery { return MonitorQuery{q.Query.Limit(n)} }

// OrderByDesc preserves the generated relationship methods after ordering.
func (q MonitorQuery) OrderByDesc(name string) MonitorQuery {
	return MonitorQuery{q.Query.OrderByDesc(name)}
}
