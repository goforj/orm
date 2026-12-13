package orm

import "context"

// ColumnQuery reads one mapped column with the filters and policies of its source.
type ColumnQuery[T, V any] struct {
	source Query[T]
	name   string
}

// From binds a mapped column to a query for direct reads or use with InQuery.
func (c Column[T, V]) From(source querySource[T]) ColumnQuery[T, V] {
	if c.model == nil || missingInput(source) {
		return ColumnQuery[T, V]{}
	}
	q := source.queryHandle()
	if q.model != c.model {
		return ColumnQuery[T, V]{}
	}
	return ColumnQuery[T, V]{source: q, name: c.name}
}

// First reads one value in the source order and returns sql.ErrNoRows for an empty result.
func (v ColumnQuery[T, V]) First(ctx context.Context) (V, error) {
	if v.source.model == nil {
		var zero V
		return zero, errColumn
	}
	return Value[V](ctx, v.source, v.name)
}

// All reads the selected values without hydrating the rest of each model.
func (v ColumnQuery[T, V]) All(ctx context.Context) ([]V, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	return Pluck[V](ctx, v.source, v.name)
}

// Distinct applies the source page after removing duplicate values.
func (v ColumnQuery[T, V]) Distinct(ctx context.Context) ([]V, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	return DistinctValues[V](ctx, v.source, v.name)
}

// Min returns nil when no non-null value contributed to the minimum.
func (v ColumnQuery[T, V]) Min(ctx context.Context) (*V, error) {
	return v.extreme(ctx, "MIN")
}

// Max returns nil when no non-null value contributed to the maximum.
func (v ColumnQuery[T, V]) Max(ctx context.Context) (*V, error) {
	return v.extreme(ctx, "MAX")
}

// extreme retains the field type for aggregates that preserve their input type.
func (v ColumnQuery[T, V]) extreme(ctx context.Context, function string) (*V, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	return Aggregate[V](ctx, v.source, function, v.name)
}

// membershipSource lets a condition keep a nested query without allocating a method closure.
type membershipSource interface {
	compileMembership(DB, []string, string) (predicate, error)
}

// subquery matches the projected value type across different source models.
type subquery[V any] interface {
	membershipSource
	All(context.Context) ([]V, error)
}

// compileMembership compiles the nested select without fetching its values into Go.
func (v ColumnQuery[T, V]) compileMembership(db DB, columns []string, local string) (predicate, error) {
	if v.source.model == nil || db != v.source.db {
		return predicate{}, errColumn
	}
	return membershipPredicate(columns, local, v.source, v.name, 1, "")
}

// InQuery matches a single-column subquery of the same Go value type.
func (c Column[T, V]) InQuery(values subquery[V]) Condition[T] {
	if missingInput(values) {
		return Condition[T]{}
	}
	return Condition[T]{model: c.model, left: c.name, membership: values}
}
