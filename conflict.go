package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
)

// Conflict specifies an exact unique key and the only fields to replace.
type Conflict struct {
	Columns []string
	Update  []string
}

// FindOrCreate keeps the visible row that owns the selected unique key.
func (c ConflictTarget[T]) FindOrCreate(ctx context.Context, defaults T) (T, error) {
	return c.source.FindOrCreate(ctx, defaults, c.keys...)
}

// InsertOrIgnore keeps the first row for each selected unique key without replacing existing values.
func (c ConflictTarget[T]) InsertOrIgnore(ctx context.Context, rows []T) error {
	if len(c.keys) == 0 {
		return errColumn
	}
	return c.source.InsertOrIgnore(ctx, rows, c.keys...)
}

// UpsertMany handles a single conflict column and one replacement field.
// Use OnConflict and Replace for typed keys and fields.
func (q Query[T]) UpsertMany(ctx context.Context, rows []T, target, update string) error {
	return q.Upsert(ctx, rows, Conflict{Columns: []string{target}, Update: []string{update}})
}

// Upsert applies rows in input order without retrieving generated IDs or replaying callbacks.
func (q Query[T]) Upsert(ctx context.Context, rows []T, c Conflict) error {
	return upsertRows(ctx, q, rows, c, nil)
}

// Upsert uses the selected key and replacement columns for every row in the batch.
func (r Replacement[T]) Upsert(ctx context.Context, rows []T) error {
	return r.source.Upsert(ctx, rows, r.target)
}

// UpsertReturning applies one replacement and reloads the visible row by its exact
// conflict key on the same writer. A failed read or AfterFind rolls back the write.
// As with Upsert, the input must have no generated ID or model create hooks.
func (r Replacement[T]) UpsertReturning(ctx context.Context, row T) (T, error) {
	var saved T
	if err := upsertRows(ctx, r.source, []T{row}, r.target, &saved); err != nil {
		var zero T
		return zero, err
	}
	return saved, nil
}

// upsertRows keeps the conflict rules identical for imports and single-row writes.
// Only a returning write needs to retain the lookup predicates on every dialect.
func upsertRows[T any](ctx context.Context, q Query[T], rows []T, c Conflict, saved *T) error {
	if err := conflictKey(q, c.Columns); err != nil {
		return err
	}
	fields := q.model.insertColumns()
	if len(c.Update) == 0 {
		return errors.New("invalid upsert shape")
	}
	for i, k := range c.Update {
		if !q.model.writable(k) || slices.Contains(c.Columns, k) || slices.Contains(c.Update[:i], k) {
			return errors.New("invalid replacement")
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return q.db.run(ctx, q.model.Name, "upsert", true, true, func(ctx context.Context, d DB, e *Event) error {
		scoped, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		for _, k := range c.Update {
			if protectedColumn(scoped, k) {
				return ErrScope
			}
		}
		name, err := d.tableName(q.model.Name)
		if err != nil {
			return err
		}
		table := d.quotedName(name)
		suffix := ""
		if d.cfg.Dialect == MySQL {
			batch, err := mysqlConflict(ctx, scoped, table, c.Columns)
			if err != nil {
				return err
			}
			if batch && saved == nil {
				return batchPrimary(ctx, scoped, e, table, rows, c)
			}
		} else {
			keys, err := d.columns(c.Columns)
			if err != nil {
				return err
			}
			sets := make([]string, len(c.Update))
			for i, k := range c.Update {
				name, err := d.quote(k)
				if err != nil {
					return err
				}
				sets[i] = name + "=excluded." + name
			}
			suffix = " ON CONFLICT (" + keys + ") DO UPDATE SET " + strings.Join(sets, ",")
			var guards []string
			for _, rule := range scoped.rules {
				col, _ := d.quote(rule.Column)
				guards = append(guards, table+"."+col+"=excluded."+col)
			}
			if q.model.Deleted != "" {
				col, _ := d.quote(q.model.Deleted)
				guards = append(guards, table+"."+col+" IS NULL")
			}
			if len(guards) > 0 {
				suffix += " WHERE " + strings.Join(guards, " AND ")
			}
		}
		insert, err := insertInto(q.model, d, table, 1, suffix)
		if err != nil {
			return err
		}
		args := make([]any, len(fields))
		conn := d.conn()
		_, cached := conn.(*preparedConn)
		exec := conn.ExecContext
		lookup := saved != nil || d.cfg.Dialect == MySQL
		for i := range rows {
			var match Query[T]
			if lookup {
				match, err = conflictLookup(scoped, &rows[i], args, c.Columns)
			} else {
				err = bindConflict(&scoped, &rows[i], args, c.Columns, false)
			}
			if err != nil {
				return err
			}
			// Prepare only after binding the first row so validation still precedes driver errors.
			if i == 0 && len(rows) > 1 && d.cfg.Dialect == SQLite && !cached {
				stmt, err := d.prepareBatch(ctx, insert)
				if err != nil {
					return err
				}
				defer stmt.Close()
				exec = func(ctx context.Context, _ string, a ...any) (sql.Result, error) {
					return stmt.ExecContext(ctx, a...)
				}
			}
			var updated bool
			if d.cfg.Dialect == MySQL {
				updated, err = replaceExisting(ctx, match, name, table, c.Update, args)
				if err != nil {
					return err
				}
			}
			if !updated {
				result, err := d.execSQL(ctx, exec, insert, args...)
				if err != nil {
					return err
				}
				n, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if n != 1 {
					return ErrScope
				}
			}
			e.Rows++
			if saved != nil {
				return reloadStored(ctx, match, table, saved, e, nil)
			}
		}
		return nil
	})
}

// replaceExisting avoids MySQL's implicit choice of any conflicting unique index.
// A concurrent insert or a hidden key can fail the following INSERT, never redirect it.
func replaceExisting[T any](ctx context.Context, q Query[T], name, table string, cols []string, args []any) (bool, error) {
	exists, err := conflictExists(ctx, q, table)
	if err != nil || !exists {
		return false, err
	}
	vals := make([]any, len(cols))
	for i, col := range cols {
		vals[i] = args[slices.Index(q.model.insertColumns(), col)]
	}
	return true, changeTable(ctx, q, &Event{}, name, "update", cols, vals, storedBindings)
}

// MySQLBatchConflicts opts this query into MySQL duplicate-key statements.
// Use only on tables without insert or update triggers and with clientFoundRows
// disabled so ignored duplicates count as zero. Secondary unique indexes, policy
// and soft deletion still require locked lookups. Other dialects are unchanged.
func (q Query[T]) MySQLBatchConflicts() Query[T] {
	q.mysqlBatch = true
	return q
}

// mysqlConflict restricts duplicate-key statements to an unambiguous assigned primary key.
func mysqlConflict[T any](ctx context.Context, q Query[T], table string, columns []string) (bool, error) {
	primary, err := q.db.uniqueIndex(ctx, table, columns)
	return primary && q.mysqlBatch && q.db.cfg.Policy == nil && q.model.Deleted == "" && slices.Equal(columns, q.model.keys()), err
}

// batchPrimary uses duplicate-key replacement only when no other unique index can redirect a write.
func batchPrimary[T any](ctx context.Context, q Query[T], e *Event, table string, rows []T, c Conflict) error {
	sets := make([]string, len(c.Update))
	for i, col := range c.Update {
		name, err := q.db.quote(col)
		if err != nil {
			return err
		}
		sets[i] = name + "=VALUES(" + name + ")"
	}
	suffix := " ON DUPLICATE KEY UPDATE " + strings.Join(sets, ",")
	return batchConflict(ctx, q, e, table, rows, c.Columns, suffix, false)
}

// batchConflict keeps all chunks in the same transaction. MySQL can report zero,
// one or two affected rows for an upsert, so count accepted input records there.
func batchConflict[T any](ctx context.Context, q Query[T], e *Event, table string, rows []T, columns []string, suffix string, ignore bool) error {
	d := q.db
	width := len(q.model.insertColumns())
	size := min(500, d.budget()/width, len(rows))
	if size == 0 {
		return errors.New("unsupported row width")
	}
	args := make([]any, width*size)
	for group := range slices.Chunk(rows, size) {
		for i := range group {
			if err := bindConflict(&q, &group[i], args[i*width:(i+1)*width], columns, false); err != nil {
				return err
			}
		}
		stmt, err := insertInto(q.model, d, table, len(group), suffix)
		if err != nil {
			return err
		}
		result, err := d.execSQL(ctx, d.conn().ExecContext, stmt, args[:len(group)*width]...)
		if err != nil {
			return err
		}
		n := int64(len(group))
		if ignore {
			n, err = result.RowsAffected()
			if err != nil {
				return err
			}
		}
		e.Rows += n
	}
	return nil
}

// uniqueIndex also works on connection-local temporary tables absent from information_schema.
func (d DB) uniqueIndex(ctx context.Context, table string, keys []string) (bool, error) {
	rows, err := d.querySQL(ctx, d.conn(), "SHOW INDEX FROM "+table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return false, err
	}
	vals := make([]sql.NullString, len(names))
	dest := make([]any, len(names))
	for i := range vals {
		dest[i] = &vals[i]
	}
	indexes := map[string]map[string]bool{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return false, err
		}
		var key, col string
		unique, full := false, false
		for i, n := range names {
			switch n {
			case "Key_name":
				key = vals[i].String
			case "Column_name":
				col = vals[i].String
			case "Non_unique":
				unique = vals[i].String == "0"
			case "Sub_part":
				full = !vals[i].Valid
			}
		}
		if !unique {
			continue
		}
		if indexes[key] == nil {
			indexes[key] = map[string]bool{}
		}
		if !full {
			col = ""
		}
		indexes[key][col] = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, idx := range indexes {
		if len(idx) != len(keys) {
			continue
		}
		valid := true
		for _, key := range keys {
			valid = valid && idx[key]
		}
		if valid {
			return len(indexes) == 1 && indexes["PRIMARY"] != nil, nil
		}
	}
	return false, errors.New("no matching unique index")
}

// conflictKey restricts conflict resolution to explicit insert values with no create callbacks.
func conflictKey[T any](q Query[T], columns []string) error {
	if err := checkWrite(q, false); err != nil {
		return err
	}
	if len(columns) == 0 || q.hasCreateHooks() {
		return errors.New("invalid conflict operation")
	}
	fields := q.model.insertColumns()
	for i, k := range columns {
		if q.model.transformed(k) {
			return errStoredExpression
		}
		if !slices.Contains(fields, k) || k == q.model.Deleted || slices.Contains(columns[:i], k) {
			return errors.New("invalid conflict key")
		}
	}
	return nil
}

// conflictLookup keeps lookup predicates out of subsequent conflict rows.
func conflictLookup[T any](q Query[T], row *T, args []any, columns []string) (Query[T], error) {
	err := bindConflict(&q, row, args, columns, true)
	return q, err
}

// bindConflict freezes driver values without copying the query for each input row.
func bindConflict[T any](q *Query[T], row *T, args []any, columns []string, lookup bool) error {
	if q.model.ID != nil && *q.model.ID(row) != 0 {
		return errors.New("conflict operation requires unset generated keys")
	}
	q.model.logicalValues(row, args)
	if err := q.encodeInsert(args); err != nil {
		return err
	}
	for _, col := range columns {
		i := slices.Index(q.model.insertColumns(), col)
		v, err := driver.DefaultParameterConverter.ConvertValue(args[i])
		if err != nil || nullValue(v) {
			return errors.New("invalid conflict value")
		}
		args[i] = v
		if lookup {
			*q = q.Where(col+" = ?", v)
		}
	}
	return q.err
}

// FindOrCreate returns the visible winner of an exact unique key without replacing its values.
// The defaults must pass write policy and the winner must also pass read policy.
func (q Query[T]) FindOrCreate(ctx context.Context, defaults T, columns ...string) (T, error) {
	var saved T
	if err := conflictKey(q, columns); err != nil {
		return saved, err
	}
	err := q.db.run(ctx, q.model.Name, "find_or_create", true, true, func(ctx context.Context, d DB, e *Event) error {
		scoped, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		args := make([]any, len(q.model.insertColumns()))
		match, err := conflictLookup(scoped, &defaults, args, columns)
		if err != nil {
			return err
		}
		table, err := d.table(q.model.Name)
		if err != nil {
			return err
		}
		suffix := ""
		if d.cfg.Dialect == MySQL {
			if _, err := d.uniqueIndex(ctx, table, columns); err != nil {
				return err
			}
		} else {
			keys, err := d.columns(columns)
			if err != nil {
				return err
			}
			suffix = " ON CONFLICT (" + keys + ") DO NOTHING"
		}
		if err := findWinner(ctx, match, table, suffix, args, &saved); err != nil {
			return err
		}
		e.Rows = 1
		return afterFindRow(ctx, d, e, q.model, &saved)
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return saved, nil
}

// findWinner locks an existing MySQL key before inserting because any unique index can
// trigger ON DUPLICATE KEY. All dialects read back database defaults on the pinned writer.
func findWinner[T any](ctx context.Context, q Query[T], table, suffix string, args []any, saved *T) error {
	d := q.db
	lookup, err := storedRow(ctx, q, table, saved, nil)
	if err != nil {
		return err
	}
	if d.cfg.Dialect == MySQL {
		if err := lookup(); err != sql.ErrNoRows {
			return err
		}
	}
	insert, err := insertInto(q.model, d, table, 1, suffix)
	if err != nil {
		return err
	}
	if _, err := d.execSQL(ctx, d.conn().ExecContext, insert, args...); err != nil {
		return err
	}
	err = lookup()
	if err == sql.ErrNoRows {
		return ErrScope
	}
	return err
}

// lockedLookup uses the resolved table for both record checks and conflict reads.
func lockedLookup[T any](ctx context.Context, q Query[T], table, fields string) (string, []any, error) {
	var b strings.Builder
	b.WriteString("SELECT " + fields + " FROM " + table)
	args, err := writeWhere(ctx, q.db, &b, predicates(q), nil)
	if err != nil {
		return "", nil, err
	}
	if q.db.cfg.Dialect != SQLite {
		b.WriteString(" FOR UPDATE")
	}
	return b.String(), args, nil
}

// storedRow prepares a scoped read on the original writer and physical table.
func storedRow[T any](ctx context.Context, q Query[T], table string, saved *T, generated *int64) (func() error, error) {
	d := q.db
	visible, err := secureQuery(ctx, q, d, false)
	if err != nil {
		return nil, err
	}
	fields, err := d.columns(q.model.Columns)
	if err != nil {
		return nil, err
	}
	text, params, err := lockedLookup(ctx, visible, table, fields)
	if err != nil {
		return nil, err
	}
	dest := make([]any, len(q.model.Columns))
	q.model.Bind(saved, dest)
	q.model.bindStorage(d.cfg, q.model.Columns, dest)
	var binary binaryColumns
	binary.bind(dest)
	return func() error {
		rows, err := d.querySQL(ctx, d.conn(), text, params...)
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return err
			}
			return sql.ErrNoRows
		}
		if err := binary.scanMapped(&rows, dest); err != nil {
			return err
		}
		if rows.Next() {
			return errors.New("ambiguous conflict key")
		}
		if generated != nil && q.model.ID != nil {
			idx := slices.Index(q.model.Columns, q.model.generatedColumn())
			if idx < 0 {
				return errors.New("unmapped generated key")
			}
			if codec, ok := dest[idx].(fieldCodec); ok {
				if err := verifyGeneratedID(*q.model.ID(saved), codec, *generated); err != nil {
					return err
				}
			}
		}
		return rows.Err()
	}, nil
}
