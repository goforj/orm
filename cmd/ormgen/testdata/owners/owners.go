package catalog

import "github.com/goforj/orm/gorm"

// Relationships keeps device roles local to the model that stores the user keys.
func (d Device) Relationships(r orm.Relations) {
	r.BelongsTo(User{}, d.CreatedBy, d.Creator)
	r.BelongsTo(User{}, d.ReviewerID)
}
