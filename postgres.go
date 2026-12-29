package orm

import (
	"context"
	"strconv"
	"strings"

	"goforj.dev/orm/internal/pgcount"
)

// postgresGroup assigns one result column to each input. PostgreSQL can
// execute the CTEs in any order. A skipped insert returns NULL in its slot.
func postgresGroup[T any](ctx context.Context, q Query[T], d DB, table, key string, group []T, args []any) error {
	cols := q.model.insertColumns()
	fields, err := d.columns(cols)
	if err != nil {
		return err
	}
	width := len(cols)
	var b strings.Builder
	b.Grow(len(group) * (115 + len(table) + len(fields) + width*6))
	b.WriteString("WITH ")
	prefix := " AS (INSERT INTO " + table + " (" + fields + ") VALUES ("
	var digits [20]byte
	for i := range group {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('r')
		b.Write(strconv.AppendInt(digits[:0], int64(i), 10))
		b.WriteString(prefix)
		for j := range cols {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('$')
			b.Write(strconv.AppendInt(digits[:0], int64(i*width+j+1), 10))
		}
		b.WriteString(") RETURNING " + key + ")")
	}

	b.WriteString(" SELECT ")
	dest := make([]any, len(group))
	for i := range group {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("(TABLE r" + strconv.Itoa(i) + ")")
		dest[i] = q.model.ID(&group[i])
	}
	return d.scanRow(ctx, b.String(), args, dest...)
}

// postgresBooleanCount accepts only the immutable operands produced by typed
// equality. Logging, explicit statement scopes and transactions keep their
// original parameterized SQL and executor.
func postgresBooleanCount(ctx context.Context, d DB, query string, single *equalityFilter) (int64, bool, error) {
	if d.tx != nil || d.prepared != nil || d.directStatements || d.debug || d.cfg.Logger != nil || len(query) > maxReadBytes {
		return 0, false, nil
	}
	yes := single.args == (*[1]any)(trueOperand)
	if !yes && single.args != (*[1]any)(falseOperand) {
		return 0, false, nil
	}
	adapter := pgcount.Registered.Load()
	if adapter == nil || d.pool.Driver() != adapter.Driver {
		return 0, false, nil
	}
	n, err := adapter.Count(ctx, d.pool, query, yes)
	return n, true, err
}
