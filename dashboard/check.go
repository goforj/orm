package dashboard

import (
	"context"

	"goforj.dev/orm"
)

// Check records a monitor observation.
//
//orm:columns
type Check struct {
	ID        int64
	MonitorID int64
	Status    string
	//orm:begin relationships
	Monitor *Monitor
	Notes   []Note
	//orm:end relationships
}

// TableName identifies the table mapped by ormgen.
func (Check) TableName() string { return "checks" }

// Relationships selects notes recorded against this check.
func (Check) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}

// RecordCheck appends an observation and sets the monitor's status in the same transaction.
func RecordCheck(ctx context.Context, db orm.DB, monitorID int64, status string) error {
	return db.Transaction(ctx, func(tx orm.DB) error {
		check := Check{MonitorID: monitorID, Status: status}
		if err := check.Query(tx).Insert(ctx, &check); err != nil {
			return err
		}
		return Monitor{}.Query(tx).UpdateOne(ctx, monitorID, Monitor{}.Columns().LastStatus.Set(status))
	})
}
