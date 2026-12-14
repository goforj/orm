package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Change is implemented by generated update structs, including explicit zero values.
type Change[T any] interface{ Assignments(*T) ([]string, []any) }

// BeforeCreator can normalize a record or reject an insert before binding.
type BeforeCreator interface {
	BeforeCreate(context.Context, DB) error
}

// AfterCreator sees the assigned ID before the transaction commits.
type AfterCreator interface {
	AfterCreate(context.Context, DB) error
}

// checkWrite prevents read modifiers and missing predicates from widening writes.
func checkWrite[T any](q Query[T], filtered bool) error {
	if q.err != nil {
		return q.err
	}
	switch {
	case filtered && len(q.filters) == 0:
		return errors.New("write requires a predicate. Use WhereID or Filter")
	case !filtered && len(q.filters) > 0:
		return errors.New("this write requires an unfiltered query")
	case q.order != "":
		return errors.New("write cannot use Sort. Start from the filtered query before ordering")
	case q.offset != 0 || q.limit >= 0:
		return errors.New("write cannot use Limit or Offset. Select the target IDs first")
	case len(q.loads) > 0:
		return errors.New("write cannot load relationships. Remove With")
	case q.lock:
		return errors.New("write cannot use ForUpdate")
	case q.deletedOnly:
		return errors.New("write cannot use OnlyDeleted")
	}
	return nil
}

// Update accepts only mapped non-key fields.
func (q Query[T]) Update(ctx context.Context, change Change[T]) (int64, error) {
	cols, args, err := assignments(change)
	if err != nil {
		return 0, err
	}
	return modifyRows(ctx, q, "update", cols, args)
}

// missingInput catches typed nil pointers before invoking a generated value receiver.
func missingInput(input any) bool {
	v := reflect.ValueOf(input)
	return input == nil || v.Kind() == reflect.Pointer && v.IsNil()
}

// assignments validates the shape before a malformed update can reach a hook.
func assignments[T any](change Change[T]) ([]string, []any, error) {
	if missingInput(change) {
		return nil, nil, errors.New("missing change")
	}
	cols, args := change.Assignments(nil)
	if len(cols) == 0 || len(args) != len(cols) {
		return nil, nil, errors.New("invalid change")
	}
	return cols, args, nil
}

// Delete requires an explicit filter.
func (q Query[T]) Delete(ctx context.Context) (int64, error) {
	if col := q.model.Deleted; col != "" {
		return modifyRows(ctx, q, "delete", []string{col}, []any{time.Now().UTC()})
	}
	return modifyRows(ctx, q, "delete", nil, nil)
}

// modifyRows passes affected counts to policy hooks before committing.
func modifyRows[T any](ctx context.Context, q Query[T], op string, cols []string, values []any) (int64, error) {
	return modifyRowsChecked(ctx, q, op, cols, values, countRows)
}

type writeExpectation uint8

const (
	countRows writeExpectation = iota
	requireRow
	requireRevision
)

// modifyRowsChecked resolves missing keys and conflicts before success hooks or commit.
func modifyRowsChecked[T any](ctx context.Context, q Query[T], op string, cols []string, values []any, expect writeExpectation) (int64, error) {
	if err := checkWrite(q, true); err != nil {
		return 0, err
	}
	if filterScope(q.filters) == "all" {
		return 0, errors.New("write requires a restrictive predicate")
	}
	q.deletedOnly = op == "restore"
	// MySQL reports changed rows. Lock the match first so an unchanged value
	// cannot be mistaken for a missing row or a concurrent insert.
	lock := expect == requireRow && q.db.cfg.Dialect == MySQL
	var n int64
	err := q.db.run(ctx, q.model.Name, op, true, lock && q.db.tx == nil, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		if lock {
			if err := lockRow(ctx, q, d); err != nil {
				return err
			}
		}
		if err := executeChange(ctx, q, d, e, op, cols, values); err != nil {
			return err
		}
		n = e.Rows
		if expect == requireRevision && n != 1 {
			return ErrConflict
		}
		if expect == requireRow && n == 0 && !lock {
			return sql.ErrNoRows
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Insert publishes the generated key only after the operation succeeds.
func (q Query[T]) Insert(ctx context.Context, row *T) error {
	if row == nil {
		return errors.New("missing row")
	}
	rows := []T{*row}
	if err := q.InsertMany(ctx, rows); err != nil {
		return err
	}
	*row = rows[0]
	return nil
}

// InsertMany retains input order without assuming consecutive generated IDs.
func (q Query[T]) InsertMany(ctx context.Context, rows []T) error {
	return insertRows(ctx, q, rows, false, nil)
}

// insertRows keeps optional readback inside the create transaction and hook boundary.
func insertRows[T any](ctx context.Context, q Query[T], rows []T, reload bool, required []Constraint) error {
	if err := checkWrite(q, false); err != nil || len(rows) == 0 {
		return err
	}
	hooks := createHooks(&rows[0])
	if q.model.ID == nil && !hooks && !reload {
		return insertBatch(ctx, q, rows)
	}
	pending := slices.Clone(rows)
	for i := range pending {
		if q.model.ID != nil && *q.model.ID(&pending[i]) != 0 {
			return errors.New("expected unset key")
		}
	}
	err := q.db.run(ctx, q.model.Name, "create", true, len(rows) > 1 || hooks || reload, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		for _, r := range required {
			q.rules = append(q.rules, r)
			q = q.Where(r.Column+" = ?", r.Value)
		}
		if d.cfg.Dialect == Postgres && len(pending) > 1 && !hooks {
			if err := postgresKeys(ctx, q, d, pending); err != nil {
				return err
			}
			e.Rows = int64(len(pending))
			return nil
		}
		name, err := d.table(q.model.Name)
		if err != nil {
			return err
		}
		returning := q.model.ID != nil && d.cfg.Dialect != MySQL
		query, err := insertInto(q.model, d, name, 1, returning, "")
		if err != nil {
			return err
		}
		if len(pending) > 1 && !hooks && d.mysqlBatches() {
			if err := mysqlKeys(ctx, q, d, query, pending); err != nil {
				return err
			}
			e.Rows = int64(len(pending))
			return nil
		}
		args := make([]any, len(q.model.insertColumns()))
		exec := d.conn().ExecContext
		if d.cfg.Dialect == MySQL && len(rows) > 1 {
			stmt, err := d.tx.PrepareContext(ctx, query)
			if err != nil {
				return err
			}
			defer stmt.Close()
			exec = func(ctx context.Context, _ string, a ...any) (sql.Result, error) { return stmt.ExecContext(ctx, a...) }
		}
		for i := range pending {
			// Inspect the schema only after the first write holds the SQLite transaction.
			if i == 1 && d.cfg.Dialect == SQLite && len(pending) >= 32 && !hooks && d.rowIDAlias(ctx, name, q.model.Columns[0]) {
				returning = false
				query, err = insertInto(q.model, d, name, 1, false, "")
				if err != nil {
					return err
				}
			}
			row := &pending[i]
			if hooks {
				if err := beforeWrite(ctx, d.callback(*e), row, "create"); err != nil {
					return err
				}
			}
			var id *int64
			if q.model.ID != nil {
				id = q.model.ID(row)
				if *id != 0 {
					return errors.New("hook changed generated key")
				}
			}
			q.model.Values(row, args)
			if err := validateValues(q, args); err != nil {
				return err
			}
			if reload && len(q.model.keys()) > 1 {
				if err := freezeKeys(q, args); err != nil {
					return err
				}
			}
			if !returning {
				result, err := exec(ctx, query, args...)
				if err != nil {
					return err
				}
				if err := d.insertResult(ctx, result, id); err != nil {
					return err
				}
			} else if err := d.scanRow(ctx, id, query, args...); err != nil {
				return err
			}
			if hooks {
				var key int64
				var assigned []any
				if id != nil {
					key = *id
				} else if !q.appendOnly {
					assigned, err = q.model.identity(row)
					if err != nil {
						return err
					}
				}
				if err := afterWrite(ctx, d.callback(*e), row, "create"); err != nil {
					return err
				}
				if id == nil && !q.appendOnly {
					if err := q.model.checkIdentity(row, assigned); err != nil {
						return err
					}
				} else if id != nil && *id != key {
					return errors.New("hook changed assigned key")
				}
			}
			e.Rows++
			if reload {
				return reloadInserted(ctx, q, name, row, args, e)
			}
		}
		return nil
	})
	if err == nil {
		copy(rows, pending)
	}
	return err
}

// insertResult checks for an ignored insert before trusting the connection's last key.
func (d DB) insertResult(ctx context.Context, result sql.Result, id *int64) error {
	n, err := result.RowsAffected()
	if err != nil && d.cfg.Dialect == SQLite && id != nil {
		var changes int64
		err = d.scanRow(ctx, &changes, "SELECT changes()")
		n = changes
	}
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("missing generated row")
	}
	if id == nil {
		return nil
	}
	*id, err = result.LastInsertId()
	if err != nil && d.cfg.Dialect == SQLite {
		return d.scanRow(ctx, id, "SELECT last_insert_rowid()")
	}
	return err
}

// insertSQL emits numbered placeholders without reparsing user SQL.
func insertSQL[T any](q Query[T], d DB, n int, suffix string) (string, error) {
	name, err := d.table(q.model.Name)
	if err != nil {
		return "", err
	}
	return insertInto(q.model, d, name, n, false, suffix)
}

// insertInto reuses a single resolved table name throughout a batch.
func insertInto[T any](model *Model[T], d DB, name string, n int, returning bool, suffix string) (string, error) {
	cols := model.insertColumns()
	if len(cols) == 0 {
		return "", errors.New("no writable columns")
	}
	fields, err := d.columns(cols)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(64 + n*len(cols)*6)
	b.WriteString("INSERT INTO " + name + " (" + fields + ") VALUES ")
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		for j := range cols {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(d.param(i*len(cols) + j + 1))
		}
		b.WriteByte(')')
	}
	if returning {
		key, err := d.quote(model.Columns[0])
		if err != nil {
			return "", err
		}
		b.WriteString(" RETURNING " + key)
	}
	b.WriteString(suffix)
	return b.String(), nil
}

// InsertManyWithoutIDs runs operation hooks but rejects models needing per-row callbacks.
func (q Query[T]) InsertManyWithoutIDs(ctx context.Context, rows []T) error {
	return insertBatch(ctx, q, rows)
}

// insertBatch keeps all chunks on the selected writer and rolls back partial failures.
func insertBatch[T any](ctx context.Context, q Query[T], rows []T) error {
	if err := checkWrite(q, false); err != nil || len(rows) == 0 {
		return err
	}
	if createHooks(&rows[0]) {
		return errors.New("row hooks require InsertMany")
	}
	width := len(q.model.insertColumns())
	if width < 1 || width > 900 {
		return errors.New("unsupported row width")
	}
	for i := range rows {
		if q.model.ID != nil && *q.model.ID(&rows[i]) != 0 {
			return errors.New("batch requires unset keys")
		}
	}
	size := min(128, 900/width, len(rows))
	// A plain InnoDB insert fails as one statement. PostgreSQL needs a savepoint
	// after a statement error and SQLite triggers can silently skip a row.
	// DB.run still encloses any before or after hooks in a transaction.
	atomic := q.db.cfg.Dialect != MySQL || len(rows) > size
	return q.db.run(ctx, q.model.Name, "create", true, atomic, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		args := make([]any, size*width)
		query := ""
		for chunk := range slices.Chunk(rows, size) {
			if query == "" || len(chunk) != size {
				var err error
				query, err = insertSQL(q, d, len(chunk), "")
				if err != nil {
					return err
				}
			}
			for i := range chunk {
				values := args[i*width : (i+1)*width]
				q.model.Values(&chunk[i], values)
				if err := validateValues(q, values); err != nil {
					return err
				}
			}
			result, err := d.conn().ExecContext(ctx, query, args[:len(chunk)*width]...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != int64(len(chunk)) {
				return errors.New("incomplete batch")
			}
			e.Rows += n
		}
		return nil
	})
}

// executeChange compiles assignments only after all mandatory predicates have been applied.
func executeChange[T any](ctx context.Context, q Query[T], d DB, e *Event, op string, cols []string, values []any) error {
	name, err := d.table(q.model.Name)
	if err != nil {
		return err
	}
	return changeTable(ctx, q, d, e, name, op, cols, values)
}

// changeTable keeps a conflict update on the physical table whose key was locked.
func changeTable[T any](ctx context.Context, q Query[T], d DB, e *Event, name, op string, cols []string, values []any) error {
	var b strings.Builder
	if op == "delete" && len(cols) == 0 {
		b.WriteString("DELETE FROM " + name)
	} else {
		b.WriteString("UPDATE " + name + " SET ")
		for i, col := range cols {
			if protectedColumn(q, col) || op == "update" && !q.model.writable(col) {
				return q.model.updateColumnError(col)
			}
			if slices.Contains(cols[:i], col) {
				return fmt.Errorf("update assigns %s more than once", col)
			}
			id, err := d.quote(col)
			if err != nil {
				return err
			}
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(id + "=")
			if field, ok := values[i].(Assignment[T]); ok {
				if field.model == nil || field.model != q.model || field.name != col {
					return errColumn
				}
				if _, ok := field.value.(increment); ok && !q.model.numeric(col) {
					return errors.New("expected numeric column")
				}
				values[i] = field.value
			}
			if step, ok := values[i].(increment); ok {
				b.WriteString(id + "+")
				values[i] = step.delta
			}
			b.WriteString(d.param(i + 1))
		}
	}
	args, err := writeWhere(ctx, q.db, &b, q.filters, slices.Clip(values))
	if err != nil {
		return err
	}
	result, err := d.conn().ExecContext(ctx, b.String(), args...)
	if err != nil {
		return err
	}
	e.Rows, err = result.RowsAffected()
	return err
}

// InsertWithDefaults omits explicitly named defaulted columns without treating zero as missing.
// Use Defaults with typed columns before Insert.
// Read the row again to observe computed fields and database defaults.
func (q Query[T]) InsertWithDefaults(ctx context.Context, row *T, first string, more ...string) error {
	return omitDefaults(q, append([]string{first}, more...)).Insert(ctx, row)
}

// omitDefaults retains the full read mapping while narrowing insert bindings.
func omitDefaults[T any](q Query[T], omit []string) Query[T] {
	if len(omit) == 0 {
		return q
	}
	m := *q.model
	for i, k := range omit {
		if !m.writable(k) || !slices.Contains(m.Defaults, k) || slices.Contains(omit[:i], k) {
			q.err = errors.New("invalid default column")
			return q
		}
	}
	all := m.insertColumns()
	keep := make([]int, 0, len(all))
	m.InsertColumns = make([]string, 0, len(all))
	for i, k := range all {
		if !slices.Contains(omit, k) {
			keep = append(keep, i)
			m.InsertColumns = append(m.InsertColumns, k)
		}
	}
	bind := m.Values
	m.Values = func(r *T, args []any) {
		raw := make([]any, len(all))
		bind(r, raw)
		for i, k := range keep {
			args[i] = raw[k]
		}
	}
	q.model = &m
	return q
}

// rowIDAlias requires an INTEGER primary key without a separate primary index.
// A descending primary key or a WITHOUT ROWID table has its own index.
// When schema inspection is unavailable, keep using RETURNING for every row.
func (d DB) rowIDAlias(ctx context.Context, quoted, key string) bool {
	const check = `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name=? AND type='INTEGER' AND pk=1)
 AND NOT EXISTS (SELECT 1 FROM pragma_index_list(?) WHERE origin='pk')`
	table := strings.Trim(quoted, `"`)
	var alias bool
	return d.scanRow(ctx, &alias, check, table, key, table) == nil && alias
}
