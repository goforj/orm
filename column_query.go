package orm

import (
	"context"
)

// ColumnQuery reads one mapped column with the filters and policies of its source.
type ColumnQuery[T, V, A any] struct {
	source Query[T]
	name   string
}

// From preserves nulls in individual rows while returning a single pointer for extrema.
func (c NullableColumn[T, V]) From(source querySource[T]) ColumnQuery[T, *V, V] {
	v := c.Column.From(source)
	return ColumnQuery[T, *V, V]{source: v.source, name: v.name}
}

// From binds a mapped column to a query for direct reads or use with InQuery.
func (c Column[T, V]) From(source querySource[T]) ColumnQuery[T, V, V] {
	if c.model == nil || missingInput(source) {
		return ColumnQuery[T, V, V]{}
	}
	q := source.queryHandle()
	if q.model != c.model {
		return ColumnQuery[T, V, V]{}
	}
	return ColumnQuery[T, V, V]{source: q, name: c.name}
}

// First reads one value in the source order and returns sql.ErrNoRows for an empty result.
func (v ColumnQuery[T, V, A]) First(ctx context.Context) (V, error) {
	if v.source.limit != 0 {
		v.source.limit = 1
	}
	return firstRow(v.All(ctx))
}

// All reads the selected values without hydrating the rest of each model.
func (v ColumnQuery[T, V, A]) All(ctx context.Context) ([]V, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	if validIdentifier(v.name) {
		return Pluck[V](ctx, v.source, v.name)
	}
	if len(v.source.loads) != 0 {
		return nil, errColumn
	}
	expr := v.source.model.selectAs(v.name, "")
	return read(ctx, v.source, nil, func(row *V, dest []any) { dest[0] = row }, nil, []Calculation[T]{expr}, nil)
}

// Distinct applies the source page after removing duplicate values.
func (v ColumnQuery[T, V, A]) Distinct(ctx context.Context) ([]V, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	if err := v.source.checkDistinct(v.name); err != nil {
		return nil, err
	}
	v.source.distinct = true
	return v.All(ctx)
}

// Min returns nil when no non-null value contributed to the minimum.
func (v ColumnQuery[T, V, A]) Min(ctx context.Context) (*A, error) {
	return v.extreme(ctx, "MIN")
}

// Max returns nil when no non-null value contributed to the maximum.
func (v ColumnQuery[T, V, A]) Max(ctx context.Context) (*A, error) {
	return v.extreme(ctx, "MAX")
}

// extreme retains the field type for aggregates that preserve their input type.
func (v ColumnQuery[T, V, A]) extreme(ctx context.Context, function string) (*A, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	return aggregateValue[A](ctx, v.source, function, v.name)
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
func (v ColumnQuery[T, V, A]) compileMembership(db DB, columns []string, local string) (predicate, error) {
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
