package orm

import (
	"context"
	"errors"
	"slices"
)

// Bound keeps fluent chains on the generated model type without exposing a shared mutable query.
type Bound[T any, K comparable, Q any] struct {
	Query[T]
	wrap  func(Bound[T, K, Q]) Q
	parts func(K) []any
}

// Bind joins a generated model, its typed key and its relationship methods.
// A nil parts function binds a scalar key directly.
func Bind[T any, K comparable, Q any](db DB, m *Model[T], parts func(K) []any, wrap func(Bound[T, K, Q]) Q) Q {
	return wrap(Bound[T, K, Q]{m.Query(db), wrap, parts})
}

// PrepareQuery builds a session-free constructor for generated query types.
// Keep the adapter on the mapping so starting a query never allocates a closure.
func (m *Model[T]) PrepareQuery[K comparable, Q ~struct{ Bound[T, K, Q] }](parts func(K) []any) func(DB) Q {
	plans := &modelSQL{createHooks: supportsCreateHooks[T]()}
	wrap := func(b Bound[T, K, Q]) Q { return Q{b} }
	return func(db DB) Q {
		// Build the result in place so each new chain avoids copying a full Query through a temporary.
		return Q{Bound[T, K, Q]{
			Query: Query[T]{model: m, db: db, plans: plans, limit: -1},
			wrap:  wrap,
			parts: parts,
		}}
	}
}

// next preserves model-specific methods when a generic operation returns a new query.
func (b Bound[T, K, Q]) next(q Query[T]) Q { b.Query = q; return b.wrap(b) }

// Where retains typed paths on a filtered query.
// Prefer Filter with typed columns for new predicates.
func (b Bound[T, K, Q]) Where(s string, a ...any) Q { return b.next(b.Query.Where(s, a...)) }

// With retains typed paths when several loads share a root.
func (b Bound[T, K, Q]) With(paths ...Load[T]) Q { return b.next(b.Query.With(paths...)) }

// Limit keeps typed paths after pagination.
func (b Bound[T, K, Q]) Limit(n int) Q { return b.next(b.Query.Limit(n)) }

// OrderByDesc keeps typed paths after sorting.
// Use Sort with a column's Desc method for a typed key.
func (b Bound[T, K, Q]) OrderByDesc(col string) Q { return b.next(b.Query.OrderByDesc(col)) }

// ByID filters on every part of the generated key.
func (b Bound[T, K, Q]) ByID(ctx context.Context, id K) (T, error) {
	b.addKey(id)
	return readFirst(ctx, &b.Query)
}

// WhereID scopes writes and reads to one complete key.
func (b Bound[T, K, Q]) WhereID(id K) Q {
	b.addKey(id)
	return b.wrap(b)
}

// byKey never drops a predicate supplied before a key lookup.
func (b Bound[T, K, Q]) byKey(id K) Query[T] {
	b.addKey(id)
	return b.Query
}

// addKey updates only the method receiver's local copy so a branch never modifies its source.
func (b *Bound[T, K, Q]) addKey(id K) {
	q := &b.Query
	keys := q.model.keys()
	if b.parts == nil {
		if len(keys) != 1 {
			q.err = errors.New("incomplete key")
			return
		}
		if len(q.model.Keys) == 0 {
			valueFilter(q, keys[0], "= ?", id)
			return
		}
		addKeyFilter(q, keys[0], id)
		return
	}
	values := b.parts(id)
	if len(keys) != len(values) {
		q.err = errors.New("incomplete key")
		return
	}
	for i, k := range keys {
		addKeyFilter(q, k, values[i])
	}
}

// addKeyFilter avoids parsing a fixed equality expression while preserving mapped key validation.
func addKeyFilter[T any](q *Query[T], column string, value any) {
	if !validIdentifier(column) || !slices.Contains(q.model.Columns, column) {
		*q = q.Where(column+" = ?", value)
		return
	}
	valueFilter(q, column, "= ?", value)
}

// keys exposes scalar and compound key names in binding order.
func (m *Model[T]) keys() []string {
	if len(m.Keys) > 0 {
		return m.Keys
	}
	return m.Columns[:1]
}

// generatedColumn identifies the one compound key component omitted from
// insert bindings. An ambiguous mapping cannot safely publish a generated ID.
func (m *Model[T]) generatedColumn() string {
	if len(m.Keys) == 1 {
		return m.Keys[0]
	}
	if len(m.Keys) == 0 {
		return m.Columns[0]
	}
	var generated string
	cols := m.insertColumns()
	for _, key := range m.Keys {
		if !slices.Contains(cols, key) {
			if generated != "" {
				return ""
			}
			generated = key
		}
	}
	return generated
}

// insertColumns excludes generated fields and includes caller-assigned keys.
func (m *Model[T]) insertColumns() []string {
	if m.InsertColumns != nil {
		return m.InsertColumns
	}
	if m.ID != nil && len(m.Keys) == 1 {
		if i := slices.Index(m.Columns, m.Keys[0]); i > 0 {
			return slices.Concat(m.Columns[:i], m.Columns[i+1:])
		}
	}
	return m.Columns[1:]
}

// writable rejects identity and computed field changes.
func (m *Model[T]) writable(name string) bool {
	return !slices.Contains(m.keys(), name) && slices.Contains(m.insertColumns(), name) && name != m.Deleted
}
