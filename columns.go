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

// ConflictTarget names the exact unique index for a replacement.
type ConflictTarget[T any] struct {
	keys []column[T]
}

// OnConflict identifies a unique key, including composite keys, in database order.
func OnConflict[T any](first column[T], rest ...column[T]) ConflictTarget[T] {
	return ConflictTarget[T]{append([]column[T]{first}, rest...)}
}

// Replacement keeps the conflict key and replacement columns bound to the same model.
type Replacement[T any] struct {
	keys, changes []column[T]
}

// Replace limits a conflicting write to the selected columns.
func (c ConflictTarget[T]) Replace(first column[T], rest ...column[T]) Replacement[T] {
	return Replacement[T]{c.keys, append([]column[T]{first}, rest...)}
}

// resolve translates a typed conflict at the boundary shared with batch imports.
func (r Replacement[T]) resolve(m *Model[T]) Conflict {
	c := Conflict{Columns: make([]string, len(r.keys)), Update: make([]string, len(r.changes))}
	for i, k := range r.keys {
		c.Columns[i] = columnName(m, k)
	}
	for i, k := range r.changes {
		c.Update[i] = columnName(m, k)
	}
	return c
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
