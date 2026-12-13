package orm

import "errors"

// Column identifies a scalar field by its owning model and Go value type.
type Column[T, V any] struct {
	model *Model[T]
	name  string
}

// BindColumn connects a generated selector to the same ordinal used by the row scanner.
// An invalid position yields an unusable selector, never a fallback to the first column.
func BindColumn[T, V any](model *Model[T], position int) Column[T, V] {
	if model == nil || position < 0 || position >= len(model.Columns) {
		return Column[T, V]{}
	}
	return Column[T, V]{model, model.Columns[position]}
}

// TextColumn adds text predicates only to mapped string fields.
type TextColumn[T any, V ~string] struct{ Column[T, V] }

// BindTextColumn preserves a named string type when generating selectors.
func BindTextColumn[T any, V ~string](model *Model[T], position int) TextColumn[T, V] {
	return TextColumn[T, V]{BindColumn[T, V](model, position)}
}

// NullableColumn binds a pointer field while keeping fallbacks typed to its element.
type NullableColumn[T, V any] struct{ Column[T, *V] }

// BindNullableColumn gives a generated pointer selector its non-null fallback type.
func BindNullableColumn[T, V any](model *Model[T], position int) NullableColumn[T, V] {
	return NullableColumn[T, V]{BindColumn[T, *V](model, position)}
}

// valueColumn preserves both model and value type across specialized selectors.
type valueColumn[T, V any] interface{ scalar() Column[T, V] }

// scalar exposes the common binding for operations shared by all column kinds.
func (c Column[T, V]) scalar() Column[T, V] { return c }

// column keeps heterogeneous fields on the same model when their values are not needed.
type column[T any] interface {
	mapping() (*Model[T], string)
}

// mapping identifies the exact binding, including caller-supplied column overrides.
func (c Column[T, V]) mapping() (*Model[T], string) { return c.model, c.name }

// columnName refuses selectors from another mapping of the same Go type.
func columnName[T any](m *Model[T], c column[T]) string {
	if !missingInput(c) {
		if owner, name := c.mapping(); owner != nil && owner == m {
			return name
		}
	}
	return ""
}

// ConflictTarget binds the exact unique key to the query that will write the rows.
type ConflictTarget[T any] struct {
	source Query[T]
	keys   []string
}

// OnConflict identifies a unique key, including composite keys, in database order.
func (q Query[T]) OnConflict(first column[T], rest ...column[T]) ConflictTarget[T] {
	return ConflictTarget[T]{q, q.columnNames(first, rest)}
}

// Replacement keeps the conflict key and replacement columns bound to the same query.
type Replacement[T any] struct {
	source Query[T]
	target Conflict
}

// Replace limits a conflicting write to the selected columns.
func (c ConflictTarget[T]) Replace(first column[T], rest ...column[T]) Replacement[T] {
	return Replacement[T]{c.source, Conflict{Columns: c.keys, Update: c.source.columnNames(first, rest)}}
}

// errColumn indicates a selector outside the current mapping.
var errColumn = errors.New("expected a column from this model")

// columnNames snapshots selectors before callers can reuse their argument buffers.
func (q Query[T]) columnNames(first column[T], more []column[T]) []string {
	names := make([]string, 1+len(more))
	names[0] = columnName(q.model, first)
	for i, c := range more {
		names[i+1] = columnName(q.model, c)
	}
	return names
}
