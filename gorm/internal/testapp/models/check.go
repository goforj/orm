package models

import "github.com/goforj/orm/gorm"

// CheckID identifies one observation.
type CheckID int64

// Check belongs to a monitor and can own notes independent of the monitor's notes.
type Check struct {
	ID        CheckID
	MonitorID MonitorID
	Status    string
	Note      *string
	CheckRelations
}

// Relationships declares how to disambiguate notes on checks from notes on monitors.
func (Check) Relationships(s *Store) {
	orm.PolymorphicMany(s.Checks.Notes, s.Notes.OwnerKind.Eq(CheckOwner), s.Notes.OwnerID)
}
