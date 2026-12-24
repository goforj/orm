package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// OrderBy keeps the generated path methods after applying an ascending order.
// Use Sort with a column's Asc method for a typed key.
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
// Use Sort with a column's Asc method for a typed key.
func (p Path[P, C]) OrderBy(col string) Path[P, C] {
	p = p.scoped()
	p.child = p.child.OrderBy(col)
	return p
}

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
	return inspectFields(ctx, q, nil, nil)
}

// inspectFields follows the execution path through routing, visibility and projection.
func inspectFields[T any](ctx context.Context, q Query[T], columns []string, calculations []Calculation[T]) (string, int, error) {
	if q.err != nil {
		return "", 0, q.err
	}
	if q.model == nil {
		return "", 0, errColumn
	}
	if columns == nil && len(calculations) == 0 {
		columns = q.model.Columns
	}
	d, err := q.db.pin(ctx, q.model.Name, q.lock)
	if err != nil {
		return "", 0, err
	}
	q, err = secureQuery(ctx, q, d, false)
	if err != nil {
		return "", 0, err
	}
	text, args, err := selectFields(ctx, q, d, "", false, columns, calculations)
	return text, len(args), err
}

// Each streams scalar models on one connection. Returning an error closes the cursor.
func (q Query[T]) Each(ctx context.Context, visit func(T) error) error {
	if visit == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("missing Each callback")
	}
	return eachRow(ctx, q, nil, func(row *T) (bool, error) { return true, visit(*row) }, nil)
}

// eachRow lets the loader release a cursor once all requested pages are full.
// Only internal link scans can reuse a scratch row. A binding may retain pointers to its own fields.
func eachRow[T any](ctx context.Context, q Query[T], scratch *T, visit func(*T) (bool, error), selected *[]T) error {
	if q.err != nil {
		return q.err
	}
	if len(q.loads) > 0 && selected == nil {
		return errors.New("streaming does not load relationships")
	}
	return q.db.run(ctx, q.model.Name, "select", q.lock, false, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, false)
		if err != nil {
			return err
		}
		query, args, err := selectFields(ctx, q, d, "", false, q.model.Columns, nil)
		if err != nil {
			return err
		}
		rows, err := d.querySQL(ctx, d.conn(), query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		dest := make([]any, len(q.model.Columns))
		var binary binaryColumns
		for rows.Next() {
			row := scratch
			if row == nil {
				row = new(T)
			} else {
				var zero T
				*row = zero
			}
			q.model.Bind(row, dest)
			q.model.bindStorage(d.cfg, q.model.Columns, dest)
			binary.bind(dest)
			if err := binary.scanMapped(&rows, dest); err != nil {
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
				if err := load.attach(ctx, d, q.model, *selected); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Aggregate returns nil for a group with no non-null values. The driver checks the result type.
func Aggregate[R, T any](ctx context.Context, source querySource[T], function, column string) (*R, error) {
	q := source.queryHandle()
	if q.err != nil {
		return nil, q.err
	}
	if q.model == nil || !slices.Contains(q.model.Columns, column) {
		return nil, errColumn
	}
	return aggregateValue[R](ctx, q, function, column)
}

// aggregateValue accepts mapped scalar expressions from typed selectors.
func aggregateValue[R, T any](ctx context.Context, q Query[T], function, column string) (*R, error) {
	if q.err != nil {
		return nil, q.err
	}
	if q.model.transformed(column) {
		return nil, errStoredExpression
	}
	if !mappedScalar(column, q.model.Columns) {
		return nil, errColumn
	}
	if err := aggregateScope(q); err != nil {
		return nil, err
	}
	function = strings.ToUpper(function)
	switch function {
	case "SUM", "AVG", "MIN", "MAX":
	default:
		return nil, errors.New("unknown aggregate function")
	}
	var value *R
	err := q.db.run(ctx, q.model.Name, "aggregate", false, false, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, false)
		if err != nil {
			return err
		}
		var name strings.Builder
		d.writeScalar(&name, column)
		query, args, err := selectSQL(ctx, q, d, function+"("+name.String()+")", true)
		if err != nil {
			return err
		}
		dest := []any{&value}
		var binary binaryColumns
		binary.bind(dest)
		if err := d.scanRow(ctx, query, args, dest...); err != nil {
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
// In a transaction, return errors to the owner for rollback. Use a nested
// Transaction to isolate a failure and continue the outer transaction.
// The scanner must consume results synchronously and may not keep the cursor.
func (d DB) Raw(ctx context.Context, text string, scan func(*sql.Rows) error, args ...any) error {
	return d.raw(ctx, text, args, func(rows *statementRows, _ *Event) error {
		if rows.trace != nil {
			rows.trace.rows = -1
		}
		return scan(rows.Rows)
	})
}

// raw keeps the scope restrictions and transaction boundary identical for both SQL readers.
func (d DB) raw(ctx context.Context, text string, args []any, scan func(*statementRows, *Event) error) error {
	if d.cfg.Policy != nil || d.cfg.Table != nil || d.cfg.Resolve != nil || d.shard != "" {
		return ErrScope
	}
	// Standalone SQL can write before scanning fails. An existing transaction
	// owns rollback unless run needs a savepoint for mutating hooks.
	return d.run(ctx, "", "raw", true, d.tx == nil, func(ctx context.Context, db DB, e *Event) error {
		rows, err := db.querySQL(ctx, db.conn(), text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		if err := scan(&rows, e); err != nil {
			rows.finish(err)
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// A scanner can close its cursor before the operation is canceled.
		return ctx.Err()
	})
}

// OnlyDeleted restricts reads to soft-deleted rows without removing the application policy.
// Restore is the only write allowed through this query.
func (b Bound[T, K, Q]) OnlyDeleted() Q {
	if b.model.Deleted == "" {
		b.err = errors.New("model does not support soft deletion")
	}
	b.deletedOnly = true
	return b.wrap(b)
}

// Value reads one mapped column using the caller's ordering and returns sql.ErrNoRows on absence.
func Value[R, T any](ctx context.Context, source querySource[T], column string) (R, error) {
	q := source.queryHandle()
	if q.limit != 0 {
		q.limit = 1
	}
	return firstRow(Pluck[R](ctx, q, column))
}

// DistinctValues applies the page after deduplication. Only the selected column can order it.
func DistinctValues[R, T any](ctx context.Context, source querySource[T], column string) ([]R, error) {
	q := source.queryHandle()
	if err := checkDistinct(q, column); err != nil {
		return nil, err
	}
	q.distinct = true
	return Pluck[R](ctx, q, column)
}

// checkDistinct keeps a distinct page ordered only by its selected expression.
func checkDistinct[T any](q Query[T], column string) error {
	if q.model.transformed(column) {
		return errStoredExpression
	}
	order := strings.TrimSuffix(q.order, " NULLS FIRST")
	order = strings.TrimSuffix(order, " NULLS LAST")
	if q.lock || order != "" && order != column && order != column+" DESC" {
		return errors.New("distinct values require an unlocked query ordered by the selected column")
	}
	return nil
}

type lockWait uint8

const (
	skipLocked lockWait = iota + 1
	noWait
)

// SkipLocked lets a worker skip rows already claimed by another transaction.
func (b Bound[T, K, Q]) SkipLocked() Q { return withWait(b, skipLocked) }

// NoWait asks the server to return an error immediately on a conflicting row lock.
func (b Bound[T, K, Q]) NoWait() Q { return withWait(b, noWait) }

// withWait rejects contradictory policies and never acquires a lock implicitly.
func withWait[T any, K comparable, Q any](b Bound[T, K, Q], mode lockWait) Q {
	if !b.lock || b.wait != 0 && b.wait != mode {
		b.err = errors.New("expected ForUpdate with one lock wait policy")
	}
	b.wait = mode
	return b.wrap(b)
}
