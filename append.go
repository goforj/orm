package orm

import "context"

// AppendQuery exposes only reads and inserts for rows without an identity.
// It deliberately does not embed Query or expose a mutable query handle.
type AppendQuery[T any] struct{ q Query[T] }

// AppendOnly binds a generated keyless mapping without assuming its first column is a key.
func AppendOnly[T any](db DB, m *Model[T]) AppendQuery[T] {
	q := m.Query(db)
	q.appendOnly = true
	return AppendQuery[T]{q}
}

// Where filters reads without authorizing filtered inserts.
func (a AppendQuery[T]) Where(expr string, args ...any) AppendQuery[T] {
	a.q = a.q.Where(expr, args...)
	return a
}

// OrderBy orders entries by a mapped column.
func (a AppendQuery[T]) OrderBy(column string) AppendQuery[T] {
	a.q = a.q.OrderBy(column)
	return a
}

// OrderByDesc supports newest-first reads without an implicit identity tie-breaker.
func (a AppendQuery[T]) OrderByDesc(column string) AppendQuery[T] {
	a.q = a.q.OrderByDesc(column)
	return a
}

// Limit bounds a read without requiring a cursor key.
func (a AppendQuery[T]) Limit(n int) AppendQuery[T] {
	a.q = a.q.Limit(n)
	return a
}

// First returns sql.ErrNoRows when the filter matches nothing.
func (a AppendQuery[T]) First(ctx context.Context) (T, error) { return a.q.First(ctx) }

// All preserves duplicates, including rows with identical values in every column.
func (a AppendQuery[T]) All(ctx context.Context) ([]T, error) { return a.q.All(ctx) }

// Count counts matching entries including duplicates.
func (a AppendQuery[T]) Count(ctx context.Context) (int64, error) { return a.q.Count(ctx) }

// Insert runs create hooks without assigning an identity.
func (a AppendQuery[T]) Insert(ctx context.Context, row *T) error { return a.q.Insert(ctx, row) }

// InsertMany appends entries in one transaction.
func (a AppendQuery[T]) InsertMany(ctx context.Context, rows []T) error {
	return a.q.InsertMany(ctx, rows)
}

// With loads related models without treating an entry as a relationship owner with a key.
func (a AppendQuery[T]) With(paths ...Load[T]) AppendQuery[T] {
	a.q = a.q.With(paths...)
	return a
}

// queryHandle supports read-only projections. WhereSubquery rejects keyless roots.
func (a AppendQuery[T]) queryHandle() Query[T] { return a.q }

// Exists stops at the first visible entry without assuming an identity.
func (a AppendQuery[T]) Exists(ctx context.Context) (bool, error) { return a.q.Exists(ctx) }

// keylessReads keeps an existing append-only handle from being wrapped into a delete-capable one.
type keylessReads[T any] = AppendQuery[T]

// KeylessQuery adds filtered cleanup to a table without a primary key.
// Only models explicitly declared keyless expose this operation.
type KeylessQuery[T any] struct{ keylessReads[T] }

// Keyless binds a table whose rows can be removed as a set but have no individual identity.
func Keyless[T any](db DB, m *Model[T]) KeylessQuery[T] {
	return KeylessQuery[T]{AppendOnly(db, m)}
}

// Delete removes every visible matching row, including duplicates. A filter is required.
func (k KeylessQuery[T]) Delete(ctx context.Context) (int64, error) {
	if k.q.model == nil {
		return 0, ErrScope
	}
	return k.q.Delete(ctx)
}

// Report binds aggregate fields without exposing writes on a keyless table.
func (a AppendQuery[T]) Report(sample any) Report[T] { return a.q.Report(sample) }

// Scan projects append-only rows without imposing an identity or dropping duplicates.
func (a AppendQuery[T]) Scan(ctx context.Context, dest any, calculations ...Calculation[T]) error {
	return a.q.Scan(ctx, dest, calculations...)
}
