package uptime

import (
	"context"

	"github.com/goforj/orm"
	"gorm.io/gorm"
)

// Check records a monitor observation.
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
func RecordCheck(ctx context.Context, db *gorm.DB, monitorID int64, status string) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		check := Check{MonitorID: monitorID, Status: status}
		if err := check.Query(tx).Insert(ctx, &check); err != nil {
			return err
		}
		n, err := (Monitor{}).Query(tx).Where("id = ?", monitorID).Update(ctx, MonitorStatusUpdate{LastStatus: status})
		if err == nil && n == 0 {
			// MySQL can report zero when the parent already has this status.
			_, err = (Monitor{}).Query(tx).ByID(ctx, monitorID)
		}
		return err
	})
}
