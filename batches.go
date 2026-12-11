package orm

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"iter"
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

// AllAfter returns the ordered records following last, respecting Limit and selected relationships.
// Pass the final record of a previous page read with the same filters and ordering.
func (q Query[M, K, Q]) AllAfter(ctx context.Context, last M) ([]M, error) {
	if q.offset != nil && *q.offset > 0 {
		return nil, errors.New("orm: AllAfter cannot combine a cursor with an offset")
	}
	if err := q.cursorScope(); err != nil {
		return nil, err
	}
	next, err := q.afterRow(&last)
	if err != nil {
		return nil, err
	}
	return q.Reader.Where(next).All(ctx)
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
	terms := slices.Clone(q.order)
	for _, name := range q.layout.tieBreakers(q.key.name) {
		if !slices.ContainsFunc(terms, func(o clause.OrderByColumn) bool { return o.Column.Name == name }) {
			terms = append(terms, clause.OrderByColumn{Column: clause.Column{Name: name}})
		}
	}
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
	return Predicate[M]{q.layout, clause.Or(branches...)}, nil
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
