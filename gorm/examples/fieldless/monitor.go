// Package fieldless demonstrates relationships on records that contain only persisted values.
package fieldless

import (
	"context"

	"github.com/goforj/orm/gorm"
)

//go:generate go run -C ../../../cmd/ormgen . -dir $PWD -model Monitor=monitors -model Check=monitor_checks -column Check.MonitorID=probe_ref

// MonitorID identifies the owner of a check history.
type MonitorID int64

// Monitor stays the same shape regardless of which queries a caller runs.
type Monitor struct {
	ID      MonitorID
	Name    string
	Enabled bool
}

// Checks loads one monitor's checks in primary-key order.
func (m *MonitorTable) Checks(ctx context.Context, id MonitorID) ([]Check, error) {
	checks := &m.store.Checks
	return checks.Where(checks.MonitorID.Eq(id)).All(ctx)
}

// ChecksByMonitor loads histories in batches and groups the results by monitor ID.
func (m *MonitorTable) ChecksByMonitor(ctx context.Context, monitors []Monitor) (map[MonitorID][]Check, error) {
	return orm.Related(ctx, monitors, m.ID, m.store.Checks.MonitorID)
}

// CheckID identifies an observation.
type CheckID int64

// Check carries the foreign key that identifies its monitor.
type Check struct {
	ID        CheckID
	MonitorID MonitorID
	Status    string
	Note      *string
}
