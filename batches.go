package orm

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"

	"gorm.io/gorm/clause"
)

// Batches iterates ordered root records using keyset pagination. Each page and its requested
// relationships finish loading before the caller receives the slice. Break to stop fetching.
func (q Query[M, K, Q]) Batches(ctx context.Context, size int) iter.Seq2[[]M, error] {
	return func(yield func([]M, error) bool) {
		if size <= 0 {
			yield(nil, errors.New("orm: batch size must be positive"))
			return
		}
		if err := q.cursorScope(); err != nil {
			yield(nil, err)
			return
		}
		base := q.Reader
		remaining := -1
		if base.limit != nil {
			remaining = *base.limit
		}
		page := base
		for remaining != 0 {
			take := size
			if remaining > 0 {
				take = min(take, remaining)
			}
			rows, err := page.Limit(take).All(ctx)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(rows) == 0 {
				return
			}
			if remaining > 0 {
				remaining -= len(rows)
			}
			last := len(rows) < take || remaining == 0
			if !last {
				next, err := q.afterRow(&rows[len(rows)-1])
				if err != nil {
					yield(nil, err)
					return
				}
				page = base.Where(next)
				page.offset = nil
			}
			if !yield(rows, nil) || last {
				return
			}
		}
	}
}

// AllWithCount returns the current page and the total matching root rows before pagination.
// It issues separate count and page queries. Use suitable transaction isolation for a consistent snapshot.
func (q Query[M, K, Q]) AllWithCount(ctx context.Context) ([]M, int64, error) {
	if _, ok := q.layout.db.Statement.Clauses["LIMIT"]; ok {
		return nil, 0, errors.New("orm: apply pagination to the model query for AllWithCount")
	}
	total, err := q.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// PageAfter returns up to Limit rows and reports whether another page exists without counting.
// Pass nil for the first page, then the last visible row with the same filters and ordering.
// Use a positive limit and no offset. Only visible rows load their selected relationships.
func (q Query[M, K, Q]) PageAfter(ctx context.Context, last *M) ([]M, bool, error) {
	if q.limit == nil || *q.limit <= 0 || *q.limit == math.MaxInt {
		return nil, false, errors.New("orm: PageAfter requires a positive limit with room for one more row")
	}
	page, err := q.cursorPage(last, "PageAfter")
	if err != nil {
		return nil, false, err
	}
	return page.Limit(*q.limit+1).readPage(ctx, *q.limit)
}

// AllAfter returns the ordered records following last, respecting Limit and selected relationships.
// Pass the final record of a previous page read with the same filters and ordering.
func (q Query[M, K, Q]) AllAfter(ctx context.Context, last M) ([]M, error) {
	page, err := q.cursorPage(&last, "AllAfter")
	if err != nil {
		return nil, err
	}
	return page.All(ctx)
}

// cursorPage keeps the first and subsequent requests on the same keyset ordering.
func (q Query[M, K, Q]) cursorPage(last *M, method string) (Reader[M, K], error) {
	if q.offset != nil && *q.offset > 0 {
		return q.Reader, fmt.Errorf("orm: %s cannot combine a cursor with an offset", method)
	}
	if err := q.cursorScope(); err != nil {
		return q.Reader, err
	}
	if last == nil {
		return q.Reader, nil
	}
	next, err := q.afterRow(last)
	if err != nil {
		return q.Reader, err
	}
	return q.Reader.Where(next), nil
}

// cursorScope ensures the cursor can account for every sort and pagination term.
func (q Query[M, K, Q]) cursorScope() error {
	for _, name := range []string{"ORDER BY", "LIMIT"} {
		if _, ok := q.layout.db.Statement.Clauses[name]; ok {
			return errors.New("orm: apply ordering and pagination to the model query for keyset reads")
		}
	}
	return nil
}

// afterRow builds a lexicographic seek predicate ending at the unique primary key.
func (q Query[M, K, Q]) afterRow(row *M) (Predicate[M], error) {
	terms := q.layout.stableOrder(q.key.name, q.order)
	var prefix, branches []clause.Expression
	for _, term := range terms {
		idx := slices.IndexFunc(q.layout.cols, func(c columnMap[M]) bool { return c.name == term.Column.Name })
		if idx < 0 {
			return Predicate[M]{}, fmt.Errorf("orm: unknown cursor column %q", term.Column.Name)
		}
		value, err := driver.DefaultParameterConverter.ConvertValue(q.layout.cols[idx].value(row))
		if err != nil {
			return Predicate[M]{}, err
		}
		// A consumer may edit page contents before asking for the following page.
		if b, ok := value.([]byte); ok {
			value = bytes.Clone(b)
		}
		// Primary keys cannot be NULL, so their seek can use a single index range.
		nullsLast := !q.primaryColumn(term.Column.Name) && ((q.layout.db.Dialector.Name() == "postgres") != term.Desc)
		next := afterValue(term, value, nullsLast)
		if next != nil {
			branches = append(branches, clause.And(append(slices.Clone(prefix), next)...))
		}
		if term.Column.Name == q.key.name {
			break
		}
		prefix = append(prefix, clause.Eq{Column: term.Column, Value: value})
	}
	return Predicate[M]{owner: q.layout, expr: clause.Or(branches...)}, nil
}

// afterValue follows the database's default NULL placement for this sort direction.
func afterValue(term clause.OrderByColumn, value driver.Value, nullsLast bool) clause.Expression {
	column := term.Column
	if value == nil {
		if nullsLast {
			return nil
		}
		return clause.Neq{Column: column, Value: nil}
	}
	var next clause.Expression = clause.Gt{Column: column, Value: value}
	if term.Desc {
		next = clause.Lt{Column: column, Value: value}
	}
	if nullsLast {
		return clause.Or(next, clause.Eq{Column: column, Value: nil})
	}
	return next
}
