package models

import "github.com/goforj/orm/gorm"

// MonitorID identifies a monitored endpoint.
type MonitorID int64

// Monitor exposes its optional profile, observations, labels and notes.
type Monitor struct {
	ID      MonitorID
	Name    string
	Enabled bool
	MonitorRelations
}

// Relationships declares how to fetch this model's navigations and their inverses.
func (Monitor) Relationships(s *Store) {
	m := s.Monitors
	s.HasMany(m.Checks, s.Checks.MonitorID, s.Checks.Monitor)
	orm.HasOne(m.Profile, m.ID, s.Profiles.MonitorID, s.Profiles.Monitor)
	orm.ManyToMany(m.Tags, s.MonitorTags.MonitorID, s.MonitorTags.TagID, s.Tags.Monitors)
	orm.PolymorphicMany(m.Notes, s.Notes.OwnerKind.Eq(MonitorOwner), s.Notes.OwnerID)
}
