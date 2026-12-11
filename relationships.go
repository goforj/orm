package orm

// Relationships describes the model declarations read by ormgen during sync.
// Pass a child field such as Check{}.MonitorID and, optionally, the parent navigation field.
type Relationships interface {
	// HasOne maps at most one child row to each parent.
	HasOne(childKey any, destination ...any)
	// HasMany maps a batch of child rows to each parent.
	HasMany(childKey any, destination ...any)
	// ManyToMany follows two fields on the same join model to the target model.
	ManyToMany(target any, sourceKey, targetKey any, destination ...any)
	// MorphMany selects child rows by both their shared owner key and stored owner kind.
	MorphMany(childKey any, kindField string, kind string, destination ...any)
}
