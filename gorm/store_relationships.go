package orm

// CollectionField is the collection argument of a store relationship declaration.
type CollectionField interface {
	bindMany(*Source, ColumnField, ReferenceField)
}

// ColumnField identifies a scalar column accepted by the store declaration API.
type ColumnField interface{ columnField() }

// ReferenceField identifies the inverse pointer on a child record.
type ReferenceField interface{ referenceField() }

// columnField limits store declarations to ORM column handles.
func (Column[M, V]) columnField() {}

// referenceField limits inverse arguments to ORM reference handles.
func (*One[C, P]) referenceField() {}

// BindHasMany binds a generated store's collection and its inverse through a required or nullable child column.
// ormgen checks the model and key types in model declarations before writing the store.
func BindHasMany(source *Source, collection CollectionField, key ColumnField, inverse ReferenceField) {
	collection.bindMany(source, key, inverse)
}

// bindMany restores the concrete types carried by the collection before installing either loader.
func (m *Many[P, C, K]) bindMany(source *Source, key ColumnField, inverse ReferenceField) {
	if source == nil || m.table.store != source {
		panic("orm: collection belongs to another store")
	}
	parent, ok := inverse.(*One[C, P])
	if !ok {
		panic("orm: incompatible HasMany inverse")
	}
	switch fk := key.(type) {
	case Column[C, K]:
		HasMany(m, fk, parent)
	case Column[C, *K]:
		HasMany(m, Nullable(fk), parent)
	default:
		panic("orm: incompatible HasMany key")
	}
}
