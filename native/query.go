package native

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Model describes generated accessors for one table with an int64 primary key.
type Model[T any] struct {
	Name    string
	Columns []string
	ID      func(*T) *int64
	Bind    func(*T, []any)
	Values  func(*T, []any)
}

// Load attaches a relationship to a whole page on the root connection.
type Load[T any] func(context.Context, DB, []T) error
type predicate struct {
	column, op string
	args       []any
}

// Query stores a reusable value description without a mutable statement.
type Query[T any] struct {
	db      DB
	model   *Model[T]
	filters []predicate
	loads   []Load[T]
	order   string
	hint    int
	limit   int
	lock    bool
	err     error
}

// Query binds a model to a session without acquiring a connection.
func (m *Model[T]) Query(d DB) Query[T] { return Query[T]{model: m, db: d, limit: -1} }

// Where supports a deliberate subset of parameterized comparisons.
func (q Query[T]) Where(expr string, args ...any) Query[T] {
	col, op, _ := strings.Cut(expr, " ")
	valid := false
	switch op {
	case "= ?", "<> ?", "< ?", "> ?", "<= ?", ">= ?":
		valid = len(args) == 1
	case "BETWEEN ? AND ?":
		valid = len(args) == 2
	case "IN ?":
		valid = len(args) > 0
	}
	if !valid || !slices.Contains(q.model.Columns, col) {
		q.err = fmt.Errorf("unsupported predicate %q", expr)
		return q
	}
	q.filters = append(slices.Clip(q.filters), predicate{col, op, slices.Clone(args)})
	return q
}

// Limit bounds root rows before loading related records.
func (q Query[T]) Limit(n int) Query[T] {
	if n < 0 {
		q.err = errors.New("negative limit")
	}
	q.limit = n
	return q
}

// OrderByDesc selects a mapped sort key.
func (q Query[T]) OrderByDesc(col string) Query[T] {
	if !slices.Contains(q.model.Columns, col) {
		q.err = errors.New("unknown sort key")
	}
	q.order = col
	return q
}

// ForUpdate requires a writer transaction so locks survive the read.
func (q Query[T]) ForUpdate() Query[T] { q.lock = true; return q }

// With appends typed child loaders without mutating a shared base query.
func (q Query[T]) With(paths ...Load[T]) Query[T] {
	q.loads = append(slices.Clip(q.loads), paths...)
	return q
}

// filtersSQL compiles parameters in statement order, including preceding assignments.
func (q Query[T]) filtersSQL(b *strings.Builder, args []any) ([]any, error) {
	if len(q.filters) > 0 {
		n := 0
		for _, p := range q.filters {
			n += len(p.args)
		}
		args = slices.Grow(args, n)
	}
	for i, p := range q.filters {
		if i == 0 {
			b.WriteString(" WHERE ")
		} else {
			b.WriteString(" AND ")
		}
		col, err := q.db.quote(p.column)
		if err != nil {
			return nil, err
		}
		b.WriteString(col)
		b.WriteByte(' ')
		op, _, _ := strings.Cut(p.op, "?")
		b.WriteString(op)
		if p.op == "IN ?" {
			b.WriteByte('(')
		}
		for j, v := range p.args {
			if j > 0 {
				if p.op == "IN ?" {
					b.WriteByte(',')
				} else {
					b.WriteString(" AND ")
				}
			}
			args = append(args, v)
			b.WriteString(q.db.param(len(args)))
		}
		if p.op == "IN ?" {
			b.WriteByte(')')
		}
	}
	return args, nil
}

// columns quotes each field from the static model mapping.
func (d DB) columns(names []string) (string, error) {
	var b strings.Builder
	for i, n := range names {
		col, err := d.quote(n)
		if err != nil {
			return "", err
		}
		if i != 0 {
			b.WriteByte(',')
		}
		b.WriteString(col)
	}
	return b.String(), nil
}

// selectSQL keeps row windows separate from scalar aggregates.
func (q Query[T]) selectSQL(d DB, projection string, aggregate bool) (string, []any, error) {
	table, err := d.table(q.model.Name)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	b.Grow(80 + len(projection))
	b.WriteString("SELECT ")
	b.WriteString(projection)
	b.WriteString(" FROM ")
	b.WriteString(table)
	args, err := q.filtersSQL(&b, nil)
	if err != nil {
		return "", nil, err
	}
	if !aggregate {
		if q.order != "" {
			s, err := d.quote(q.order)
			if err != nil {
				return "", nil, err
			}
			b.WriteString(" ORDER BY " + s + " DESC")
		}
		if q.limit >= 0 {
			b.WriteString(" LIMIT " + strconv.Itoa(q.limit))
		}
		if q.lock {
			if d.tx == nil || d.cfg.Dialect == SQLite {
				return "", nil, errors.New("locking requires a server transaction")
			}
			b.WriteString(" FOR UPDATE")
		}
	}
	return b.String(), args, nil
}

type querySource[T any] interface{ queryHandle() Query[T] }

// queryHandle lets model wrappers participate in projections without unwrapping.
func (q Query[T]) queryHandle() Query[T] { return q }

// Project scans a narrow list before releasing the cursor to nested queries.
func Project[R, T any](ctx context.Context, source querySource[T], cols []string, bind func(*R, []any)) ([]R, error) {
	q := source.queryHandle()
	if len(cols) == 0 {
		return nil, errors.New("empty projection")
	}
	if len(q.loads) > 0 {
		return nil, errors.New("projection cannot load relationships")
	}
	for _, col := range cols {
		if !slices.Contains(q.model.Columns, col) {
			return nil, errors.New("unknown projection")
		}
	}
	return read(ctx, q, cols, bind, nil)
}

// read closes the cursor before invoking child loaders on a single connection.
func read[R, T any](ctx context.Context, q Query[T], cols []string, bind func(*R, []any), loads []Load[R]) ([]R, error) {
	if q.err != nil {
		return nil, q.err
	}
	var result []R
	err := q.db.run(ctx, q.model.Name, "select", q.lock, false, func(ctx context.Context, d DB, e *Event) error {
		fields, err := d.columns(cols)
		if err != nil {
			return err
		}
		query, args, err := q.selectSQL(d, fields, false)
		if err != nil {
			return err
		}
		rows, err := d.conn().QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		result = make([]R, 0, max(q.hint, min(256, q.limit)))
		dest := make([]any, len(cols))
		for rows.Next() {
			var zero R
			result = append(result, zero)
			bind(&result[len(result)-1], dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		e.Rows = int64(len(result))
		if len(result) > 0 {
			for _, load := range loads {
				if err := load(ctx, d, result); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// All returns a fully attached page or a single error.
func (q Query[T]) All(ctx context.Context) ([]T, error) {
	return read(ctx, q, q.model.Columns, q.model.Bind, q.loads)
}

// First preserves an explicit zero limit.
func (q Query[T]) First(ctx context.Context) (T, error) {
	if q.limit != 0 {
		q.limit = 1
	}
	rows, err := q.All(ctx)
	if len(rows) == 0 {
		var zero T
		if err == nil {
			err = sql.ErrNoRows
		}
		return zero, err
	}
	return rows[0], err
}

// ByID keeps all caller predicates on a key lookup.
func (q Query[T]) ByID(ctx context.Context, id int64) (T, error) {
	return q.Where(q.model.Columns[0]+" = ?", id).First(ctx)
}

// Count counts the entire filtered set.
func (q Query[T]) Count(ctx context.Context) (int64, error) { return q.scalar(ctx, false) }

// Exists stops after the first matching row.
func (q Query[T]) Exists(ctx context.Context) (bool, error) {
	n, err := q.scalar(ctx, true)
	return n != 0, err
}

// scalar rejects options that would silently change a count or a lock.
func (q Query[T]) scalar(ctx context.Context, exists bool) (int64, error) {
	if q.err != nil {
		return 0, q.err
	}
	if q.lock || q.limit >= 0 || q.order != "" || len(q.loads) > 0 {
		return 0, errors.New("aggregate requires a filtered query without a page")
	}
	var n int64
	err := q.db.run(ctx, q.model.Name, "aggregate", false, false, func(ctx context.Context, d DB, e *Event) error {
		projection := "COUNT(*)"
		if exists {
			projection = "1"
		}
		query, args, err := q.selectSQL(d, projection, true)
		if err != nil {
			return err
		}
		if exists {
			query += " LIMIT 1"
		}
		err = d.conn().QueryRowContext(ctx, query, args...).Scan(&n)
		if exists && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		e.Rows = n
		return err
	})
	return n, err
}

// Many loads children in bounded groups and attaches them by parent key.
func Many[P, C any](parent *Model[P], child *Model[C], column string, key func(*C) int64, set func(*P, []C), scope func(Query[C]) Query[C]) Load[P] {
	return func(ctx context.Context, d DB, parents []P) error {
		for group := range slices.Chunk(parents, 500) {
			ids := make([]any, len(group))
			for i := range group {
				ids[i] = *parent.ID(&group[i])
			}
			q := child.Query(d)
			q.hint = len(group) * 2
			if scope != nil {
				q = scope(q)
			}
			if q.model != child || q.db != d || q.limit >= 0 {
				return errors.New("invalid child scope")
			}
			rows, err := q.Where(column+" IN ?", ids...).All(ctx)
			if err != nil {
				return err
			}
			matches := make(map[int64][]C, len(group))
			// Allocate child segments once after counting fanout, preserving query order.
			counts := make(map[int64]int, len(group))
			for i := range rows {
				counts[key(&rows[i])]++
			}
			storage := make([]C, len(rows))
			for id, n := range counts {
				matches[id] = storage[:0:n]
				storage = storage[n:]
			}
			for i := range rows {
				k := key(&rows[i])
				matches[k] = append(matches[k], rows[i])
			}
			for i := range group {
				set(&group[i], matches[*parent.ID(&group[i])])
			}
		}
		return nil
	}
}

// Pluck binds a single projected column using the driver's normal conversions.
func Pluck[R, T any](ctx context.Context, q querySource[T], column string) ([]R, error) {
	return Project(ctx, q, []string{column}, func(v *R, dest []any) { dest[0] = v })
}
