package orm

import "slices"

// Assignment binds a single replacement to its model. It is a Change just like a generated update.
type Assignment[T any] struct {
	model *Model[T]
	name  string
	value any
}

// Set writes an explicit value, including false, zero or nil.
func (c Column[T, V]) Set(value V) Assignment[T] {
	return Assignment[T]{c.model, c.name, value}
}

// Add changes a numeric column in the same statement as the other assignments.
func (c Column[T, V]) Add(amount int64) Assignment[T] {
	return Assignment[T]{c.model, c.name, increment(amount)}
}

// Assignments keeps the mapping attached until the query checks the target.
func (a Assignment[T]) Assignments(_ *T) ([]string, []any) {
	return []string{a.name}, []any{a}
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
