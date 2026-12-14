package orm

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// postgresKeys tags each result with its input position so gaps and suppressed inserts are observable.
func postgresKeys[T any](ctx context.Context, q Query[T], d DB, rows []T) error {
	table, err := d.table(q.model.Name)
	if err != nil {
		return err
	}
	key, err := d.quote(q.model.Columns[0])
	if err != nil {
		return err
	}
	cols := q.model.insertColumns()
	fields, err := d.columns(cols)
	if err != nil {
		return err
	}
	width := len(cols)
	if width == 0 || width > 65535 {
		return errors.New("unsupported row width")
	}
	size := min(128, len(rows), 65535/width)
	args := make([]any, size*width)

	var query string
	for group := range slices.Chunk(rows, size) {
		if query == "" || len(group) != size {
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
			writeKeyResults(&b, len(group))
			query = b.String()
		}
		for i := range group {
			values := args[i*width : (i+1)*width]
			q.model.Values(&group[i], values)
			if err := validateValues(q, values); err != nil {
				return err
			}
		}
		if err := readKeys(ctx, q, d, query, args[:len(group)*width], group); err != nil {
			return err
		}
	}
	return nil
}

// readKeys validates the entire result before the caller can see any generated ID.
func readKeys[T any](ctx context.Context, q Query[T], d DB, query string, args []any, group []T) error {
	rows, err := d.conn().QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var seen [128]bool
	var i, count int
	var id int64
	for rows.Next() {
		if err := rows.Scan(&i, &id); err != nil {
			return err
		}
		if i < 0 || i >= len(group) || seen[i] {
			return errors.New("invalid input position")
		}
		seen[i] = true
		count++
		*q.model.ID(&group[i]) = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(group) {
		return errors.New("missing generated key")
	}
	return nil
}

// writeKeyResults uses short unions for small batches and avoids planning a long union for larger ones.
func writeKeyResults(b *strings.Builder, size int) {
	if size <= 32 {
		for i := range size {
			if i > 0 {
				b.WriteString(" UNION ALL ")
			}
			n := strconv.Itoa(i)
			b.WriteString(" SELECT " + n + ", * FROM r" + n)
		}
		return
	}
	// A suppressed insert stays NULL in its original slot and fails the int64 scan.
	b.WriteString(" SELECT n-1,id FROM unnest(ARRAY[")
	for i := range size {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("(TABLE r" + strconv.Itoa(i) + ")")
	}
	b.WriteString("]) WITH ORDINALITY AS k(id,n)")
}
