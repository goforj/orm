package orm

import "context"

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

// From binds a mapped column to a query for direct reads.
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

// NumericQuery exposes arithmetic only when the selected column has a numeric Go type.
type NumericQuery[T, V any, N number] struct {
	ColumnQuery[T, V, N]
}

// From keeps sums in the field type and averages in floating point.
func (c NumberColumn[T, V]) From(source querySource[T]) NumericQuery[T, V, V] {
	return NumericQuery[T, V, V]{c.Column.From(source)}
}

// From preserves missing values for individual reads and skips them in aggregates.
func (c NullableNumberColumn[T, V]) From(source querySource[T]) NumericQuery[T, *V, V] {
	return NumericQuery[T, *V, V]{c.NullableColumn.From(source)}
}

// Sum returns nil when no non-null value contributes to the total.
func (v NumericQuery[T, V, N]) Sum(ctx context.Context) (*N, error) {
	return v.aggregate[N](ctx, "SUM")
}

// Avg returns a fractional mean or nil when no non-null values match.
func (v NumericQuery[T, V, N]) Avg(ctx context.Context) (*float64, error) {
	return v.aggregate[float64](ctx, "AVG")
}

// Count skips SQL NULL. Count on the model query counts every matching row.
func (v ColumnQuery[T, V, A]) Count(ctx context.Context) (int64, error) {
	return v.source.scalar(ctx, countNonNull, v.name)
}

// CountDistinct counts unique non-null values without transferring them to Go.
func (v ColumnQuery[T, V, A]) CountDistinct(ctx context.Context) (int64, error) {
	return v.source.scalar(ctx, countDistinct, v.name)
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
	return v.aggregate[A](ctx, "MIN")
}

// Max returns nil when no non-null value contributed to the maximum.
func (v ColumnQuery[T, V, A]) Max(ctx context.Context) (*A, error) {
	return v.aggregate[A](ctx, "MAX")
}

// aggregate keeps result typing independent of the scan destination for nullable columns.
func (v ColumnQuery[T, V, A]) aggregate[R any](ctx context.Context, function string) (*R, error) {
	if v.source.model == nil {
		return nil, errColumn
	}
	return aggregateValue[R](ctx, v.source, function, v.name)
}

// membershipSource retains the filtered query without allocating a closure for each condition.
type membershipSource interface {
	membershipSession() DB
	compileMembership(DB, []string, string, string) (predicate, error)
}

// membershipSession lets a relationship remember the session required by its first subquery.
func (v Query[T]) membershipSession() DB { return v.db }

// compileMembership refuses to combine queries from different sessions.
func (v Query[T]) compileMembership(db DB, columns []string, local, foreign string) (predicate, error) {
	if v.model == nil {
		return predicate{}, errColumn
	}
	if db.cfg == nil || db != v.db {
		return predicate{}, errSession
	}
	return membershipPredicate(columns, local, v, foreign, 1, "")
}

// InQuery compares against one column of a filtered query in the same statement.
func (c Column[T, V]) InQuery[R any, C comparableColumn[R, V]](source querySource[R], other C) Condition[T] {
	if missingInput(source) || missingInput(other) {
		return Condition[T]{}
	}
	q := source.queryHandle()
	model, name := other.mapping()
	if model == nil || model != q.model || name == "" {
		return Condition[T]{}
	}
	return Condition[T]{model: c.model, left: c.name, right: name, membership: q}
}

// InQuery compares the underlying values, leaving SQL NULL unmatched.
func (c NullableColumn[T, V]) InQuery[R any, C comparableColumn[R, V]](source querySource[R], other C) Condition[T] {
	return Column[T, V]{c.model, c.name}.InQuery(source, other)
}
