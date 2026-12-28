package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// insertGenerated chooses the readback strategy before the first write.
// Each chunk must yield one key per input, even if a trigger suppresses a row.
func insertGenerated[T any](ctx context.Context, q Query[T], d DB, table string, rows []T) (bool, error) {
	cols := q.model.insertColumns()
	width := len(cols)
	if d.cfg.Dialect == Postgres && width > 65535 {
		return false, errors.New("unsupported row width")
	}
	if width == 0 {
		return false, nil
	}
	key, err := d.quote(q.model.generatedColumn())
	if err != nil {
		return false, err
	}
	server := d.cfg.Dialect
	var mode mysqlReadback
	if server == MySQL {
		if len(rows) < 12 || len(q.rules) != 0 {
			return false, nil
		}
		mode, err = d.mysqlBulkKey(ctx, table, key)
		if err != nil {
			return true, err
		}
		if mode == mysqlIndividual {
			return false, nil
		}
	}
	limit := 900
	if server == Postgres {
		limit = 65535
	}
	size := min(128, len(rows), max(1, limit/width))
	args := make([]any, width*size)
	// Only one chunk needs correlation at a time. A failed candidate can
	// leave partial entries, so each attempt starts with an empty index.
	var scratch map[any]int
	for group := range slices.Chunk(rows, size) {
		values := args[:width*len(group)]
		for i := range group {
			fields := values[i*width : (i+1)*width]
			q.model.Values(&group[i], fields)
			if err := q.encodeInsert(fields); err != nil {
				return true, err
			}
		}
		if server == MySQL {
			if err := mysqlInsertGroup(ctx, q, d, table, key, group, values, mode); err != nil {
				return true, err
			}
			continue
		}
		col, index, ok := batchColumn(values, width, server, scratch)
		if server == Postgres && !ok {
			if err := postgresGroup(ctx, q, d, table, key, group, values); err != nil {
				return true, err
			}
			continue
		}
		suffix := " RETURNING " + key
		if index != nil {
			scratch = index
			name, err := d.quote(cols[col])
			if err != nil {
				return true, err
			}
			ok = sqlitePreserves(ctx, d, table, name, values[col])
			if ok {
				suffix += ", " + name
			}
		}
		if !ok {
			if err := insertSingles(ctx, q.model, d, table, suffix, group, values); err != nil {
				return true, err
			}
			continue
		}
		text, err := insertInto(q.model, d, table, len(group), suffix)
		if err != nil {
			return true, err
		}
		result, err := d.querySQL(ctx, d.conn(), text, values...)
		if err != nil {
			return true, err
		}
		if err := batchResults(result, index, q.model.ID, group); err != nil {
			return true, err
		}
	}
	return true, nil
}

// batchColumn prefers a distinct scalar over returning every field. Equal
// bindings form one group, so any returned key describes the same input.
func batchColumn(args []any, width int, dialect Dialect, scratch map[any]int) (int, map[any]int, bool) {
	same := true
	for col := range width {
		first := args[col]
		switch first.(type) {
		case nil, int64, string, bool, *int64, *string:
		default:
			same = false
			continue
		}
		for i := col + width; i < len(args); i += width {
			if args[i] == first {
				continue
			}
			if dialect == Postgres {
				// A BEFORE trigger can replace or swap even a unique input.
				return -1, nil, false
			}
			same = false
			if scratch == nil {
				scratch = make(map[any]int, len(args)/width)
			} else {
				clear(scratch)
			}
			if batchIndex(scratch, args, col, width) {
				return col, scratch, true
			}
			break
		}
	}
	return -1, nil, same
}

// batchIndex accepts only keys that can round trip through database/sql unchanged.
func batchIndex(index map[any]int, args []any, col, width int) bool {
	_, text := args[col].(string)
	for j := col; j < len(args); j += width {
		if _, isText := args[j].(string); isText != text {
			return false
		}
		switch v := args[j].(type) {
		case string, int64:
			index[v] = j / width
		default:
			return false
		}
	}
	return len(index) == len(args)/width
}

var errExtraBatchKey = errors.New("unexpected generated key")

// batchResults validates the whole result before the caller can see any keys.
func batchResults[T any](result statementRows, positions map[any]int, id func(*T) *int64, group []T) error {
	defer result.Close()
	var output struct {
		key   int64
		field any
	}
	n := 0
	for result.Next() {
		pos := n
		if n >= len(group) {
			return errExtraBatchKey
		}
		if positions != nil {
			if err := result.Scan(&output.key, &output.field); err != nil {
				return err
			}
			var ok bool
			field := output.field
			switch value := field.(type) {
			case []byte:
				field = string(value)
			case string, int64:
			default:
				return errors.New("unexpected batch key type")
			}
			if pos, ok = positions[field]; !ok {
				return errors.New("invalid batch key correlation")
			}
			delete(positions, field)
		} else if err := result.Scan(&output.key); err != nil {
			return err
		}
		*id(&group[pos]) = output.key
		n++
	}
	if err := result.Err(); err != nil {
		return err
	}
	if n != len(group) {
		return sql.ErrNoRows
	}
	return nil
}

// insertSingles reuses bound arguments when a multi-row statement would
// change validation or lose key correspondence. A nil group skips ID readback.
func insertSingles[T any](ctx context.Context, model *Model[T], d DB, table, suffix string, group []T, args []any) error {
	text, err := insertInto(model, d, table, 1, suffix)
	if err != nil {
		return err
	}
	width := len(model.insertColumns())
	stmt, err := d.prepareBatch(ctx, text)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i := range len(args) / width {
		values := args[i*width : (i+1)*width]
		var id *int64
		if group != nil {
			id = model.ID(&group[i])
		}
		if suffix == "" {
			result, err := d.execSQL(ctx, func(ctx context.Context, _ string, args ...any) (sql.Result, error) {
				return stmt.ExecContext(ctx, args...)
			}, text, values...)
			if err != nil {
				return err
			}
			if err := insertResult(result, id); err != nil {
				return err
			}
		} else {
			trace := d.traceSQL(ctx, text, values)
			err := stmt.QueryRowContext(ctx, values...).Scan(id)
			trace.single(err)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// sqlitePreserves avoids correlating by values that SQLite can coerce, such
// as a numeric string written to an integer column. Inspect the resolved
// table on the writer connection so temporary tables shadow the main schema.
func sqlitePreserves(ctx context.Context, d DB, table, column string, value any) bool {
	rows, err := d.querySQL(ctx, d.tx, "SELECT "+column+" FROM "+table+" LIMIT 0")
	if err != nil {
		return false
	}
	defer rows.Close()
	// Do not call Next. The SQLite driver can report the declared type
	// from the prepared statement without starting a WAL read snapshot.
	fields, err := rows.ColumnTypes()
	if err != nil || len(fields) != 1 {
		return false
	}
	typ := strings.ToUpper(fields[0].DatabaseTypeName())
	switch value.(type) {
	case string:
		return typ == "TEXT" || strings.HasPrefix(typ, "VARCHAR(")
	case int64:
		return typ == "INTEGER" || typ == "INT" || typ == "BIGINT"
	}
	return false
}
