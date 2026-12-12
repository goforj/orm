package native

import (
	"context"
	"errors"
	"slices"
)

// ErrConflict means the expected revision was no longer visible.
var ErrConflict = errors.New("native: revision conflict")

type increment int64

// Add applies a signed delta without a read-modify-write race.
func (q Query[T]) Add(ctx context.Context, column string, delta int64) (int64, error) {
	return q.modify(ctx, "update", []string{column}, []any{increment(delta)})
}

// CompareAndSwap increments the revision only when the key, filters and revision all match.
func (b Bound[T, K, Q]) CompareAndSwap(ctx context.Context, key K, column string, revision int64, change Change[T]) error {
	cols, values := change.Assignments(nil)
	if len(cols) == 0 || len(cols) != len(values) {
		return errors.New("invalid change")
	}
	q := b.byKey(key).Where(column+" = ?", revision)
	n, err := q.modify(ctx, "update", append(slices.Clip(cols), column), append(slices.Clip(values), increment(1)))
	if err == nil && n != 1 {
		return ErrConflict
	}
	return err
}

// Edit pairs a complete key with a change for the same model.
type Edit[K comparable, T any] struct {
	ID     K
	Change Change[T]
}

// UpdateEach applies distinct edits in caller order and rolls back the batch on error.
// Counts follow driver RowsAffected semantics, including unchanged rows on MySQL.
func (b Bound[T, K, Q]) UpdateEach(ctx context.Context, edits ...Edit[K, T]) (int64, error) {
	if len(edits) == 0 {
		return 0, b.err
	}
	seen := make(map[K]bool, len(edits))
	for _, e := range edits {
		if seen[e.ID] || e.Change == nil {
			return 0, errors.New("duplicate key or missing edit")
		}
		seen[e.ID] = true
	}
	var total int64
	err := b.db.Transaction(ctx, func(tx DB) error {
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
