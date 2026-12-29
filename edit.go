package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"maps"
	"reflect"
	"slices"
)

// ErrConflict means the expected revision was no longer visible.
var ErrConflict = errors.New("orm: revision conflict")

type increment struct{ delta any }

// Add applies a signed delta without a read-modify-write race.
// Use Update with a numeric column's Add method for a typed increment.
func (q Query[T]) Add(ctx context.Context, column string, delta int64) (int64, error) {
	if !q.model.numeric(column) {
		return 0, errors.New("expected numeric column")
	}
	return modifyRows(ctx, &q, "update", []string{column}, []any{increment{delta}})
}

// CompareAndSwap increments the revision only when the key, filters and revision all match.
// Use AtVersion and UpdateOne for a typed revision check.
func (b Bound[T, K, Q]) CompareAndSwap(ctx context.Context, key K, column string, revision int64, change Change[T]) error {
	if !b.model.numeric(column) {
		return errors.New("expected numeric revision")
	}
	cols, values, err := assignments(change, 0)
	if err != nil {
		return err
	}
	q := b.byKey(key).Where(column+" = ?", revision)
	_, err = modifyRowsChecked(ctx, q, "update", append(slices.Clip(cols), column), append(slices.Clip(values), increment{int64(1)}), requireRevision, borrowedBindings)
	return err
}

// UpdateOne applies a typed change to a visible key, returning sql.ErrNoRows if it is missing.
func (b Bound[T, K, Q]) UpdateOne(ctx context.Context, id K, change Change[T]) error {
	keys := 1
	if fields, ok := change.(changes[T]); ok && len(fields) > 0 && b.parts != nil {
		keys = max(1, len(b.model.Keys))
	}
	cols, values, err := assignments(change, b.filterBindings()+keys)
	if err != nil {
		return err
	}
	_, err = modifyRowsChecked(ctx, b.byKey(id), "update", cols, values, requireRow, changeBindingFor(change))
	return err
}

// Edit pairs a complete key with a change for the same model.
type Edit[K comparable, T any] struct {
	ID     K
	Change Change[T]
}

// Edit pairs a key and change for UpdateEach without repeating the query's type arguments.
func (b Bound[T, K, Q]) Edit(id K, change Change[T]) Edit[K, T] {
	return Edit[K, T]{ID: id, Change: change}
}

// UpdateEach applies distinct edits in caller order and rolls back the batch on error.
// Counts follow driver RowsAffected semantics, including unchanged rows on MySQL.
func (b Bound[T, K, Q]) UpdateEach(ctx context.Context, edits ...Edit[K, T]) (int64, error) {
	if len(edits) == 0 {
		return 0, b.err
	}
	seen := make(map[K]bool, len(edits))
	for _, e := range edits {
		if seen[e.ID] || missingInput(e.Change) {
			return 0, errors.New("duplicate key or missing edit")
		}
		seen[e.ID] = true
	}
	var total int64
	err := b.db.writeTransaction(ctx, b.model.Name, nil, func(tx DB) error {
		b.db = tx
		for _, e := range edits {
			n, err := b.byKey(e.ID).Update(ctx, e.Change)
			if err != nil {
				return err
			}
			total += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// numeric validates counter operations before engines such as SQLite coerce text to zero.
func (m *Model[T]) numeric(column string) bool {
	if !m.writable(column) {
		return false
	}
	dest := make([]any, len(m.Columns))
	m.Bind(new(T), dest)
	t := reflect.TypeOf(dest[slices.Index(m.Columns, column)])
	for t.Kind() == reflect.Pointer {
		if t.Implements(reflect.TypeFor[driver.Valuer]()) {
			return false
		}
		t = t.Elem()
	}
	return t.Kind() >= reflect.Int && t.Kind() <= reflect.Float64
}

// UpdateColumn applies a single bound value to a mapped field.
// Prefer Update with a column's Set method.
func (q Query[T]) UpdateColumn(ctx context.Context, column string, value any) (int64, error) {
	return modifyRows(ctx, &q, "update", []string{column}, []any{value})
}

// DeleteWhere applies the model's deletion policy to a caller-filtered set.
// Delete applies the same scope.
func (q Query[T]) DeleteWhere(ctx context.Context) (int64, error) { return q.Delete(ctx) }

// UpdateByID keeps caller predicates and sorts dynamic assignments for statement reuse.
// Use WhereID and Select for a fixed set of typed fields.
func (b Bound[T, K, Q]) UpdateByID(ctx context.Context, id K, values map[string]any) error {
	if len(values) == 0 {
		return errors.New("missing assignments")
	}
	cols := slices.Sorted(maps.Keys(values))
	args := make([]any, len(cols))
	for i, k := range cols {
		args[i] = values[k]
	}
	_, err := modifyRowsChecked(ctx, b.byKey(id), "update", cols, args, requireRow, borrowedBindings)
	return err
}

// VersionedEdit limits a revision check to one keyed update.
type VersionedEdit[T any, K comparable, Q any] struct {
	source   Bound[T, K, Q]
	column   string
	revision int64
}

// AtVersion requires the current revision to match and increments it on success.
func (b Bound[T, K, Q]) AtVersion(column valueColumn[T, int64], revision int64) VersionedEdit[T, K, Q] {
	var name string
	if !missingInput(column) {
		name = columnName(b.model, column.scalar())
	}
	return VersionedEdit[T, K, Q]{b, name, revision}
}

// UpdateOne returns ErrConflict when the row or revision is no longer visible.
func (v VersionedEdit[T, K, Q]) UpdateOne(ctx context.Context, id K, change Change[T]) error {
	return v.source.CompareAndSwap(ctx, id, v.column, v.revision, change)
}
