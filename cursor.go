package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"math"
	"slices"
	"strings"
)

// readWindow captures the continuation before child loaders or model callbacks can edit the page.
type readWindow[T any] struct {
	detectMore, more bool
	advance          func(*T) error
}

// PageAfter reads up to Limit rows and reports whether another row exists.
// Pass nil for the first page, then the last visible row with the same filters and order.
func (q Query[T]) PageAfter(ctx context.Context, last *T) ([]T, bool, error) {
	if q.limit <= 0 || q.limit == math.MaxInt {
		return nil, false, errors.New("PageAfter requires a positive limit with room for one more row")
	}
	q = cursorPage(q, last)
	page := readWindow[T]{detectMore: true}
	rows, err := read(ctx, q.Limit(q.limit+1), q.model.Columns, q.model.Bind, q.loads, nil, &page)
	if err != nil {
		return nil, false, err
	}
	return rows, page.more, nil
}

// AllAfter reads records following last, preserving filters, ordering, limits and eager loads.
func (q Query[T]) AllAfter(ctx context.Context, last T) ([]T, error) {
	return cursorPage(q, &last).All(ctx)
}

// cursorPage keeps the initial page and all continuations on a stable ordering.
func cursorPage[T any](q Query[T], last *T) Query[T] {
	if q.offset != 0 {
		q.err = errors.New("cursor cannot be combined with an offset")
		return q
	}
	q = cursorSort(stableOrder(q))
	if last == nil || q.err != nil {
		return q
	}
	return afterRow(q, last)
}

// Batches releases each page's connection before calling visit. It applies Offset once,
// then seeks past the last row so a callback can remove the rows it just processed.
// Use a consistent transaction if other writers may change the ordering.
func (q Query[T]) Batches(ctx context.Context, size int, visit func([]T) error) error {
	if size <= 0 {
		return errors.New("positive batch size required")
	}
	if q.err != nil {
		return q.err
	}
	q = cursorSort(stableOrder(q))
	if q.err != nil {
		return q.err
	}
	d, err := q.db.pin(ctx, q.model.Name, q.lock)
	if err != nil {
		return err
	}
	q.db = d
	next := q
	q.offset = 0
	remaining := q.limit
	for remaining != 0 {
		n := size
		if remaining > 0 {
			n = min(n, remaining)
		}
		window := readWindow[T]{}
		if remaining != n {
			window.advance = func(last *T) error {
				next = afterRow(q, last)
				return next.err
			}
		}
		rows, err := read(ctx, next.Limit(n), q.model.Columns, q.model.Bind, q.loads, nil, &window)
		if err != nil || len(rows) == 0 {
			return err
		}
		if err := visit(rows); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(rows) < n {
			return nil
		}
		if remaining > 0 {
			remaining -= len(rows)
		}
	}
	return nil
}

// afterRow builds a lexicographic comparison ending in the primary key.
// For example, ORDER BY score DESC,id seeks lower scores or a higher ID at the same score.
func afterRow[T any](q Query[T], last *T) Query[T] {
	keys := q.model.keys()
	if q.model.ID != nil && len(keys) == 1 && q.order == keys[0] {
		return addFilter(q, predicate{column: keys[0], op: "> ?", args: []any{*q.model.ID(last)}})
	}
	dest := make([]any, len(q.model.Columns))
	q.model.Bind(last, dest)
	var prefix []predicate
	var branches [][]predicate
	for item := range strings.SplitSeq(q.order, ",") {
		col, suffix, _ := strings.Cut(item, " ")
		idx := slices.Index(q.model.Columns, col)
		if idx < 0 {
			q.err = errors.New("unknown cursor column")
			return q
		}
		value, err := driver.DefaultParameterConverter.ConvertValue(dest[idx])
		if err != nil {
			q.err = err
			return q
		}
		primary := slices.Contains(keys, col)
		desc := strings.HasPrefix(suffix, "DESC")
		nullsLast := (q.db.cfg.Dialect == Postgres) != desc
		if _, placement, explicit := strings.Cut(suffix, "NULLS "); explicit {
			nullsLast = placement == "LAST"
		}
		if nullValue(value) {
			if primary {
				q.err = errors.New("missing cursor key")
				return q
			}
			if !nullsLast {
				branches = append(branches, append(slices.Clip(prefix), predicate{column: col, op: "IS NOT NULL"}))
			}
			prefix = append(prefix, predicate{column: col, op: "IS NULL"})
			continue
		}
		args := ownBuffers([]any{value})
		op := "> ?"
		if desc {
			op = "< ?"
		}
		branches = append(branches, append(slices.Clip(prefix), predicate{column: col, op: op, args: args}))
		if nullsLast && !primary {
			branches = append(branches, append(slices.Clip(prefix), predicate{column: col, op: "IS NULL"}))
		}
		if primary && len(keys) == 1 {
			break
		}
		prefix = append(prefix, predicate{column: col, op: "= ?", args: args})
	}
	return addFilter(q, disjunction(branches))
}
