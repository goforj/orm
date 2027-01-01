// Package dashboard shares one notes table across monitors and checks.
package dashboard

import "goforj.dev/orm"

// Relationships selects notes owned by a monitor.
func (Monitor) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}

// Relationships selects notes owned by a check.
func (Check) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}
