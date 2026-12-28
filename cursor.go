package orm

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
)

// rowPartition limits each owner independently when loading a page of children.
type rowPartition struct {
	column string
	limit  int
}

// readWindow keeps child limits and cursor state local to one read.
type readWindow[T any] struct {
	detectMore, more, first bool
	advance                 func(*T) error
	partition               rowPartition
}

// PageAfter reads up to Limit rows and reports whether another row exists.
// Pass nil for the first page, then the last visible row with the same filters and order.
func (q Query[T]) PageAfter(ctx context.Context, last *T) ([]T, bool, error) {
	if q.limit <= 0 || q.limit == math.MaxInt {
		return nil, false, errors.New("PageAfter requires a positive limit with room for one more row")
	}
	q = cursorPage(ctx, q, last)
	page := readWindow[T]{detectMore: true}
	rows, err := readModels(ctx, q.Limit(q.limit+1), &page)
	if err != nil {
		return nil, false, err
	}
	return rows, page.more, nil
}

// AllAfter reads records following last, preserving filters, ordering, limits and eager loads.
func (q Query[T]) AllAfter(ctx context.Context, last T) ([]T, error) {
	return cursorPage(ctx, q, &last).All(ctx)
}

// cursorPage keeps the initial page and all continuations on a stable ordering.
func cursorPage[T any](ctx context.Context, q Query[T], last *T) Query[T] {
	if q.offset != 0 {
		q.err = errors.New("cursor cannot be combined with an offset")
		return q
	}
	q = cursorSort(stableOrder(q))
	if last == nil || q.err != nil {
		return q
	}
	if _, hooked := any(last).(AfterFinder); hooked {
		for term := range orderTerms(q.order) {
			col, _, _ := strings.Cut(term, " ")
			if !slices.Contains(q.model.keys(), col) {
				return resumeStored(ctx, q, last)
			}
		}
	}
	return afterRow(q, last)
}

// resumeStored recovers the original sort fields when AfterFind can change
// the public row. A projection keeps the lookup scoped without running the hook twice.
func resumeStored[T any](ctx context.Context, q Query[T], last *T) Query[T] {
	keys, err := q.model.identity(last)
	if err != nil {
		q.err = err
		return q
	}
	q.db, err = q.db.pin(ctx, q.model.Name, q.lock)
	if err != nil {
		q.err = err
		return q
	}
	anchor := q.Limit(1)
	anchor.loads = nil
	anchor.order = ""
	anchor.lock = false
	anchor.wait = 0
	for i, col := range q.model.keys() {
		anchor = anchor.Where(col+" = ?", keys[i])
	}
	var row T
	fields := make([]any, len(q.model.Columns))
	q.model.Bind(&row, fields)
	var cols []string
	for term := range orderTerms(q.order) {
		col, _, _ := strings.Cut(term, " ")
		cols = append(cols, col)
	}
	_, err = firstRow(Project(ctx, anchor, cols, func(_ *struct{}, d []any) {
		for i, col := range cols {
			d[i] = fields[slices.Index(q.model.Columns, col)]
		}
	}))
	if err != nil {
		q.err = err
		return q
	}
	return afterRow(q, &row)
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
	if visit == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("missing Batches callback")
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
		rows, err := readModels(ctx, next.Limit(n), &window)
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
		value, err := boundFieldValue(dest[idx])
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
		args := captureArgs([]any{value})
		if len(keys) == 1 && q.order == keys[0] {
			return addFilter(q, predicate{column: col, op: "> ?", args: args})
		}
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
