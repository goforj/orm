package dashboard

import (
	"github.com/goforj/orm/native"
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
func (Check) Relationships(r native.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}
