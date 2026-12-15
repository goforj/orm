package orm

import (
	"context"
	"database/sql/driver"
	"fmt"
	"slices"
)

// Assignment binds a single replacement to its model. It is a Change just like a generated update.
type Assignment[T any] struct {
	model *Model[T]
	name  string
	value any
}

// Set writes an explicit value, including false, zero or nil.
func (c Column[T, V]) Set(value V) Assignment[T] {
	return Assignment[T]{c.model, c.name, typedArgument(value)}
}

// Set writes a present value, including an empty string, false or zero.
func (c NullableColumn[T, V]) Set(value V) Assignment[T] {
	// A pointer receiver may encode a different database value than the underlying scalar.
	if _, ok := any((*V)(nil)).(driver.Valuer); ok {
		return c.Column.Set(new(value))
	}
	return c.Value().Set(value)
}

// SetNull writes SQL NULL without invoking a custom value encoder.
func (c NullableColumn[T, V]) SetNull() Assignment[T] {
	return Assignment[T]{c.model, c.name, nil}
}

// Add changes a numeric column in the same statement as the other assignments.
func (c NumberColumn[T, V]) Add(amount int64) Assignment[T] {
	return Assignment[T]{c.model, c.name, increment{amount}}
}

// Add increments a present numeric value and preserves SQL NULL.
func (c NullableNumberColumn[T, V]) Add(amount int64) Assignment[T] {
	return Assignment[T]{c.model, c.name, increment{amount}}
}

// Assignments keeps the mapping attached until the query checks the target.
func (a Assignment[T]) Assignments(_ *T) ([]string, []any) {
	return []string{a.name}, []any{a}
}

// And combines assignments in one update, including atomic increments.
func (a Assignment[T]) And(next Assignment[T], rest ...Assignment[T]) Change[T] {
	fields := make(changes[T], 2+len(rest))
	fields[0], fields[1] = a, next
	copy(fields[2:], rest)
	return fields
}

// Changes combines a runtime selection of columns for Update, UpdateOne or UpdateEach.
// Use a plain change struct when the set of fields is fixed.
func Changes[T any](fields ...Assignment[T]) Change[T] {
	return changes[T](slices.Clone(fields))
}

type changes[T any] []Assignment[T]

// Assignments allocates a fresh argument list so increments are reusable across writes.
func (fields changes[T]) Assignments(_ *T) ([]string, []any) {
	names, values := make([]string, len(fields)), make([]any, len(fields))
	for i, field := range fields {
		names[i], values[i] = field.name, field
	}
	return names, values
}

// Selection restricts a model update to an explicit set of columns.
type Selection[T any] struct {
	source  Query[T]
	columns []string
}

// Select chooses the only fields Update may write, including their zero values.
func (q Query[T]) Select(first column[T], more ...column[T]) Selection[T] {
	return Selection[T]{q, columnNames(q, first, more)}
}

// Update takes values from the model in selection order. An omitted selected field writes its zero value.
func (s Selection[T]) Update(ctx context.Context, row T) (int64, error) {
	q := s.source
	if err := checkWrite(q, true); err != nil {
		return 0, err
	}
	if q.model == nil || len(q.model.Columns) == 0 || q.model.Values == nil {
		return 0, errColumn
	}
	fields := q.model.insertColumns()
	// Keep the row and the ordered subset disjoint even when the selection reverses two fields.
	values := make([]any, len(fields)+len(s.columns))
	args := values[len(fields):]
	q.model.Values(&row, values[:len(fields):len(fields)])
	for i, name := range s.columns {
		pos := slices.Index(fields, name)
		if pos < 0 {
			return 0, q.model.updateColumnError(name)
		}
		args[i] = values[pos]
	}
	return modifyRows(ctx, q, "update", s.columns, args)
}

// Add keeps the increment in the SQL statement, including fractional deltas.
func (c FloatColumn[T, V]) Add[N number](amount N) Assignment[T] {
	return Assignment[T]{c.model, c.name, increment{float64(amount)}}
}

// Add leaves SQL NULL unchanged and accepts fractional deltas.
func (c NullableFloatColumn[T, V]) Add[N number](amount N) Assignment[T] {
	return Assignment[T]{c.model, c.name, increment{float64(amount)}}
}

// updateColumnError names only known fields, never user-provided values or expressions.
func (m *Model[T]) updateColumnError(name string) error {
	if slices.Contains(m.keys(), name) {
		return fmt.Errorf("cannot update primary key %s", name)
	}
	if slices.Contains(m.Columns, name) {
		return fmt.Errorf("cannot update protected or generated column %s", name)
	}
	return fmt.Errorf("update requires a plain mapped column from %s", m.Name)
}
