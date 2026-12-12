package native

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// OrderBy keeps the generated path methods after applying an ascending order.
func (b Bound[T, K, Q]) OrderBy(col string) Q { return b.next(b.Query.OrderBy(col)) }

// Offset skips root rows before loading children.
func (b Bound[T, K, Q]) Offset(n int) Q {
	if n < 0 {
		b.err = errors.New("negative offset")
	}
	b.offset = n
	return b.wrap(b)
}

// ForUpdate preserves a generated query's model methods inside a transaction.
func (b Bound[T, K, Q]) ForUpdate() Q { return b.next(b.Query.ForUpdate()) }

// OrderBy keeps a stable child order across parent groups.
func (p Path[P, C]) OrderBy(col string) Path[P, C] { p.child = p.child.OrderBy(col); return p }

// AllWithCount applies the same mandatory scope and caller filters to both statements.
func (q Query[T]) AllWithCount(ctx context.Context) ([]T, int64, error) {
	if q.lock {
		return nil, 0, errors.New("count does not acquire row locks")
	}
	db, err := q.db.pin(ctx, q.model.Name, false)
	if err != nil {
		return nil, 0, err
	}
	q.db = db
	count := q
	count.limit = -1
	count.offset = 0
	count.order = ""
	count.loads = nil
	n, err := count.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, 0, err
	}
	return rows, n, nil
}

// Inspect returns parameterized SQL and argument count, without exposing bound values.
func (q Query[T]) Inspect(ctx context.Context) (string, int, error) {
	if q.err != nil {
		return "", 0, q.err
	}
	d, err := q.db.pin(ctx, q.model.Name, q.lock)
	if err != nil {
		return "", 0, err
	}
	q, err = q.secure(ctx, d, false)
	if err != nil {
		return "", 0, err
	}
	text, args, err := q.selectFields(ctx, d, "", false, q.model.Columns, nil)
	return text, len(args), err
}

// Each streams scalar models on one connection. Returning an error closes the cursor.
func (q Query[T]) Each(ctx context.Context, visit func(T) error) error {
	return q.each(ctx, nil, func(row *T) (bool, error) { return true, visit(*row) }, nil)
}

// each lets the loader release a cursor once all requested pages are full.
// Only internal link scans can reuse a scratch row. A binding may retain pointers to its own fields.
func (q Query[T]) each(ctx context.Context, scratch *T, visit func(*T) (bool, error), selected *[]T) error {
	if q.err != nil {
		return q.err
	}
	if len(q.loads) > 0 && selected == nil {
		return errors.New("streaming does not load relationships")
	}
	return q.db.run(ctx, q.model.Name, "select", q.lock, false, func(ctx context.Context, d DB, e *Event) error {
		q, err := q.secure(ctx, d, false)
		if err != nil {
			return err
		}
		query, args, err := q.selectFields(ctx, d, "", false, q.model.Columns, nil)
		if err != nil {
			return err
		}
		rows, err := d.conn().QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		dest := make([]any, len(q.model.Columns))
		for rows.Next() {
			row := scratch
			if row == nil {
				row = new(T)
			} else {
				var zero T
				*row = zero
			}
			q.model.Bind(row, dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			e.Rows++
			more, err := visit(row)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !more {
				break
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if selected != nil && len(*selected) > 0 {
			for _, load := range q.loads {
				if err := load.attach(ctx, d, *selected); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Batches releases each page's connection before calling application code.
// Use a stable unique order and a consistent transaction if rows may change.
func (q Query[T]) Batches(ctx context.Context, size int, visit func([]T) error) error {
	if size <= 0 {
		return errors.New("positive batch size required")
	}
	if q.err != nil {
		return q.err
	}
	q = q.stableOrder()
	d, err := q.db.pin(ctx, q.model.Name, q.lock)
	if err != nil {
		return err
	}
	q.db = d
	remaining := q.limit
	for remaining != 0 {
		n := size
		if remaining > 0 {
			n = min(n, remaining)
		}
		rows, err := q.Limit(n).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		if err := visit(rows); err != nil {
			return err
		}
		if len(rows) < n {
			return nil
		}
		q.offset += len(rows)
		if remaining > 0 {
			remaining -= len(rows)
		}
	}
	return nil
}

// Aggregate returns nil for a group with no non-null values. The driver checks the result type.
func Aggregate[R, T any](ctx context.Context, source querySource[T], function, column string) (*R, error) {
	q := source.queryHandle()
	if q.err != nil {
		return nil, q.err
	}
	if !slices.Contains(q.model.Columns, column) || q.limit >= 0 || q.offset != 0 || q.order != "" || q.lock || len(q.loads) > 0 {
		return nil, errors.New("invalid aggregate source")
	}
	function = strings.ToUpper(function)
	switch function {
	case "SUM", "AVG", "MIN", "MAX":
	default:
		return nil, errors.New("unknown aggregate function")
	}
	var value *R
	err := q.db.run(ctx, q.model.Name, "aggregate", false, false, func(ctx context.Context, d DB, e *Event) error {
		q, err := q.secure(ctx, d, false)
		if err != nil {
			return err
		}
		name, err := d.quote(column)
		if err != nil {
			return err
		}
		query, args, err := q.selectSQL(ctx, d, function+"("+name+")", true)
		if err != nil {
			return err
		}
		if err := d.scanRow(ctx, &value, query, args...); err != nil {
			return err
		}
		e.Rows = 1
		return nil
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

// Raw runs trusted dialect-specific SQL on an unscoped writer session only.
// The scanner must consume results synchronously and may not keep the cursor.
func (d DB) Raw(ctx context.Context, text string, scan func(*sql.Rows) error, args ...any) error {
	if d.cfg.Policy != nil || d.cfg.Table != nil || d.cfg.Resolve != nil || d.shard != "" {
		return ErrScope
	}
	return d.run(ctx, "", "raw", true, true, func(ctx context.Context, db DB, e *Event) error {
		rows, err := db.conn().QueryContext(ctx, text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		if err := scan(rows); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		return rows.Err()
	})
}
