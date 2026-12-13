package orm

import "context"

// Assignment pairs a typed model field with a replacement or arithmetic change.
type Assignment[T any] struct {
	model *Model[T]
	name  string
	value any
}

// Set assigns an explicit value, including false, zero or nil.
func (c Column[T, V]) Set(value V) Assignment[T] {
	return Assignment[T]{c.model, c.name, value}
}

// Increment adds a signed amount in the same statement as the other assignments.
func Increment[T, V any](c Column[T, V], amount int64) Assignment[T] {
	return Assignment[T]{c.model, c.name, delta{amount}}
}

// delta marks a request that still needs the mapping's numeric check.
type delta struct{ value int64 }

// Updates applies a runtime selection of typed assignments to a filtered set.
// Use Update with a generated change struct when the fields are known in advance.
func (q Query[T]) Updates(ctx context.Context, changes ...Assignment[T]) (int64, error) {
	if len(changes) == 0 {
		return 0, errColumn
	}
	names := make([]string, len(changes))
	args := make([]any, len(changes))
	for i, c := range changes {
		if c.model == nil || c.model != q.model {
			return 0, errColumn
		}
		names[i], args[i] = c.name, c.value
	}
	return q.modify(ctx, "update", names, args)
}
