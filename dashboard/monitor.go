// Package dashboard owns monitors and their check histories.
package dashboard

import "goforj.dev/orm"

// Monitor describes an endpoint and its optional owner.
//
//orm:columns
type Monitor struct {
	ID         int64
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
	//orm:begin relationships
	Checks []Check
	Notes  []Note
	//orm:end relationships
}

// TableName identifies the table mapped by ormgen.
func (Monitor) TableName() string { return "monitors" }

// Relationships maps check history through the unconstrained monitor ID.
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}

// MonitorStatusUpdate records an observation's status, including the empty status.
type MonitorStatusUpdate struct{ LastStatus string }

// MonitorMaintenanceUpdate changes the status, enabled flag and owner together.
type MonitorMaintenanceUpdate struct {
	MonitorStatusUpdate
	Enabled bool
	OwnerID *int64
}

// Assignment changes who owns a monitor and whether it is enabled.
type Assignment struct {
	OwnerID *int64
	Enabled bool
}

// MonitorUpdate assigns an owner and enabled state together, including nil and false.
type MonitorUpdate struct {
	Enabled bool
	OwnerID *int64
}

// MonitorEditUpdate lets callers edit status, assignment or both in one statement.
type MonitorEditUpdate struct {
	*MonitorStatusUpdate
	*Assignment
}

// Status is the original benchmark update name.
type Status = MonitorStatusUpdate
