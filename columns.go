package orm

import "errors"

// Column identifies a scalar field by its owning model and Go value type.
type Column[T, V any] struct{ boundColumn[T, V, V] }

// boundColumn separates the predicate operand V from the model's stored type S.
// Both selectors share the same operations without a runtime flag on every column.
type boundColumn[T, V, S any] struct {
	model *Model[T]
	name  string
}

// BindColumn connects a generated selector to the same ordinal used by the row scanner.
// An invalid position yields an unusable selector, never a fallback to the first column.
func BindColumn[T, V any](model *Model[T], position int) Column[T, V] {
	if model == nil || position < 0 || position >= len(model.Columns) {
		return Column[T, V]{}
	}
	return Column[T, V]{boundColumn[T, V, V]{model, model.Columns[position]}}
}

// TextColumn adds text predicates only to mapped string fields.
type TextColumn[T any, V ~string] struct{ Column[T, V] }

// BindTextColumn preserves a named string type when generating selectors.
func BindTextColumn[T any, V ~string](model *Model[T], position int) TextColumn[T, V] {
	return TextColumn[T, V]{BindColumn[T, V](model, position)}
}

// PointerColumn keeps a custom field's pointer encoder without offering NULL writes.
type PointerColumn[T, V any] struct{ boundColumn[T, V, *V] }

// BindPointerColumn connects a required pointer field to its stored representation.
func BindPointerColumn[T, V any](model *Model[T], position int) PointerColumn[T, V] {
	c := BindColumn[T, V](model, position)
	return PointerColumn[T, V]{boundColumn[T, V, *V]{c.model, c.name}}
}

// NullableColumn accepts scalar arguments and preserves SQL NULL in pointer results.
type NullableColumn[T, V any] struct{ PointerColumn[T, V] }

// BindNullableColumn gives a generated pointer selector its non-null fallback type.
func BindNullableColumn[T, V any](model *Model[T], position int) NullableColumn[T, V] {
	return NullableColumn[T, V]{BindPointerColumn[T, V](model, position)}
}

// valueColumn preserves both model and value type across specialized selectors.
type valueColumn[T, V any] interface{ scalar() Column[T, V] }

// scalar exposes the common binding for operations shared by all column kinds.
func (c boundColumn[T, V, S]) scalar() Column[T, S] {
	return Column[T, S]{boundColumn[T, S, S]{c.model, c.name}}
}

// column keeps heterogeneous fields on the same model when their values are not needed.
type column[T any] interface {
	mapping() (*Model[T], string)
}

// mapping identifies the exact binding, including caller-supplied column overrides.
func (c boundColumn[T, V, S]) mapping() (*Model[T], string) { return c.model, c.name }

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
	return ConflictTarget[T]{q, columnNames(q, first, rest)}
}

// Replacement keeps the conflict key and replacement columns bound to the same query.
type Replacement[T any] struct {
	source Query[T]
	target Conflict
}

// Replace limits a conflicting write to the selected columns.
func (c ConflictTarget[T]) Replace(first column[T], rest ...column[T]) Replacement[T] {
	return Replacement[T]{c.source, Conflict{Columns: c.keys, Update: columnNames(c.source, first, rest)}}
}

// errColumn indicates a selector outside the current mapping.
var errColumn = errors.New("expected a column from this model")

// columnNames snapshots selectors before callers can reuse their argument buffers.
func columnNames[T any](q Query[T], first column[T], more []column[T]) []string {
	names := make([]string, 1+len(more))
	names[0] = columnName(q.model, first)
	for i, c := range more {
		names[i+1] = columnName(q.model, c)
	}
	return names
}

// number limits arithmetic to primitive numeric fields and their named Go types.
type number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64
}

// NumberColumn exposes arithmetic only on generated numeric fields.
type NumberColumn[T any, V number] struct{ Column[T, V] }

// BindNumberColumn keeps arithmetic tied to the scanner's field ordinal.
func BindNumberColumn[T any, V number](model *Model[T], position int) NumberColumn[T, V] {
	return NumberColumn[T, V]{BindColumn[T, V](model, position)}
}

// NullableNumberColumn preserves NULL in reads and arithmetic.
type NullableNumberColumn[T any, V number] struct{ NullableColumn[T, V] }

// BindNullableNumberColumn retains the non-null type for sums and extrema.
func BindNullableNumberColumn[T any, V number](model *Model[T], position int) NullableNumberColumn[T, V] {
	return NullableNumberColumn[T, V]{BindNullableColumn[T, V](model, position)}
}

// NullableTextColumn keeps SQL NULL intact through text transformations.
type NullableTextColumn[T any, V ~string] struct{ NullableColumn[T, V] }

// BindNullableTextColumn connects generated nullable text selectors to the model scanner.
func BindNullableTextColumn[T any, V ~string](model *Model[T], position int) NullableTextColumn[T, V] {
	return NullableTextColumn[T, V]{BindNullableColumn[T, V](model, position)}
}

// FloatColumn accepts fractional increments while retaining numeric projections.
type FloatColumn[T any, V ~float32 | ~float64] struct{ NumberColumn[T, V] }

// BindFloatColumn connects a generated floating-point selector to its scanner.
func BindFloatColumn[T any, V ~float32 | ~float64](model *Model[T], position int) FloatColumn[T, V] {
	return FloatColumn[T, V]{BindNumberColumn[T, V](model, position)}
}

// NullableFloatColumn leaves missing measurements null during arithmetic.
type NullableFloatColumn[T any, V ~float32 | ~float64] struct{ NullableNumberColumn[T, V] }

// BindNullableFloatColumn connects a nullable floating-point selector to its scanner.
func BindNullableFloatColumn[T any, V ~float32 | ~float64](model *Model[T], position int) NullableFloatColumn[T, V] {
	return NullableFloatColumn[T, V]{BindNullableNumberColumn[T, V](model, position)}
}
