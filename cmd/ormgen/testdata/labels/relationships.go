package catalog

import "github.com/goforj/orm/gorm"

// Relationships keeps a project's own labels distinct from labels on its tickets.
func (Project) Relationships(r orm.Relationships) {
	r.HasMany(Ticket{}.ProjectID)
	r.HasOne(Policy{}.ProjectID)
	r.MorphMany(Assignment{}.OwnerID, Assignment{}.OwnerKind, "project")
}

// Relationships restricts the shared assignment table to ticket labels.
func (Ticket) Relationships(r orm.Relationships) {
	r.MorphMany(Assignment{}.OwnerID, Assignment{}.OwnerKind, "ticket")
}

// Relationships exposes both the assignment priority and its owner.
func (Label) Relationships(r orm.Relationships) {
	r.HasMany(Assignment{}.LabelID)
}

// AssignmentPriorityUpdate changes one link without rewriting its identity.
type AssignmentPriorityUpdate struct{ Priority int64 }

// AssignmentKey identifies the original link even if its priority changed after the audit entry.
func (c Change) AssignmentKey() AssignmentKey {
	return AssignmentKey{OwnerKind: c.OwnerKind, OwnerID: c.OwnerID, LabelID: c.LabelID}
}
