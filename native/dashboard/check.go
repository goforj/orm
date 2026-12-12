package dashboard

import "github.com/goforj/orm/native"

// Check belongs to a monitor and can own polymorphic notes.
type Check struct {
	ID, MonitorID int64
	Status        string
	Monitor       *Monitor
	Notes         []Note
}

var checks = native.Model[Check]{
	Name: "checks", Columns: []string{"id", "monitor_id", "status"},
	ID:     func(c *Check) *int64 { return &c.ID },
	Bind:   func(c *Check, a []any) { a[0], a[1], a[2] = &c.ID, &c.MonitorID, &c.Status },
	Values: func(c *Check, a []any) { a[0], a[1] = c.MonitorID, c.Status },
}

// Query uses the same session as the monitor.
func (Check) Query(db native.DB) native.Query[Check] { return checks.Query(db) }

// WithNotes excludes notes owned by monitors with matching IDs.
func (Check) WithNotes() native.Load[Check] {
	return native.Many(&checks, &notes, "owner_id",
		func(n *Note) int64 { return n.OwnerID },
		func(c *Check, n []Note) { c.Notes = n },
		func(q native.Query[Note]) native.Query[Note] { return q.Where("owner_kind = ?", "check") },
	)
}
