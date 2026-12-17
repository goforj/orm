package orm

import (
	"context"
	"strconv"
	"strings"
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
