package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Change is implemented by generated update structs, including explicit zero values.
type Change[T any] interface{ Assignments(*T) ([]string, []any) }

// nilWriteValue keeps absent model fields from invoking pointer-only encoders.
func nilWriteValue(value any) bool {
	v := reflect.ValueOf(value)
	if v.Kind() != reflect.Pointer || !v.IsNil() {
		return false
	}
	_, encoder := value.(driver.Valuer)
	return encoder
}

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
	return checkLocalWrite(&q, filtered)
}

// checkLocalWrite validates an execution-local query without copying its description.
func checkLocalWrite[T any](q *Query[T], filtered bool) error {
	if q.err != nil {
		return q.err
	}
	switch {
	case filtered && !q.filtered():
		return errors.New("write requires a predicate. Use WhereID or Filter")
	case !filtered && q.filtered():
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

// assignmentBuffer keeps a single change and up to two filter operands in private storage.
type assignmentBuffer struct {
	column [1]string
	value  [3]any
}

// bind leaves capacity for the key when the update uses a cached equality plan.
func (b *assignmentBuffer) bind(column string, value any) ([]string, []any) {
	b.column[0], b.value[0] = column, value
	return b.column[:], b.value[:1]
}

// assignmentBuffers never retain application data after a synchronous update completes.
var assignmentBuffers = sync.Pool{New: func() any { return new(assignmentBuffer) }}

// changesBuffer bounds pooled storage while reserving room for ordinary filters.
type changesBuffer struct {
	columns [8]string
	values  [16]any
}

// changesBuffers reuse scratch space without retaining models or captured values.
var changesBuffers = sync.Pool{New: func() any { return new(changesBuffer) }}

// Update accepts only mapped non-key fields.
func (q Query[T]) Update(ctx context.Context, change Change[T]) (int64, error) {
	if field, ok := change.(Assignment[T]); ok {
		buffer := assignmentBuffers.Get().(*assignmentBuffer)
		defer func() {
			*buffer = assignmentBuffer{}
			assignmentBuffers.Put(buffer)
		}()
		cols, args := buffer.bind(field.name, change)
		return modifyLocalRowsChecked(ctx, &q, "update", cols, args, countRows, ownedBindings)
	}
	filterArgs := q.filterBindings()
	if fields, ok := change.(changes[T]); ok && fields.fitsBuffer(filterArgs) {
		buffer := changesBuffers.Get().(*changesBuffer)
		defer func() {
			*buffer = changesBuffer{}
			changesBuffers.Put(buffer)
		}()
		cols, args := buffer.columns[:len(fields)], buffer.values[:len(fields)]
		fields.bind(cols, args)
		return modifyLocalRowsChecked(ctx, &q, "update", cols, args, countRows, ownedBindings)
	}
	cols, args, err := assignments(change, filterArgs)
	if err != nil {
		return 0, err
	}
	return modifyLocalRowsChecked(ctx, &q, "update", cols, args, countRows, changeBindingFor(change))
}

// missingInput catches typed nil pointers before invoking a generated value receiver.
func missingInput(input any) bool {
	v := reflect.ValueOf(input)
	return input == nil || v.Kind() == reflect.Pointer && v.IsNil()
}

// assignmentRef borrows an immutable captured field without boxing a copy.
type assignmentRef[T any] *Assignment[T]

// fitsBuffer reserves space for the predicates already present on the query.
func (fields changes[T]) fitsBuffer(filters int) bool {
	return len(fields) > 0 && len(fields) <= len(changesBuffer{}.columns) &&
		filters <= len(changesBuffer{}.values)-len(fields)
}

// bind borrows immutable captured assignments until the synchronous write returns.
func (fields changes[T]) bind(cols []string, args []any) {
	for i := range fields {
		cols[i], args[i] = fields[i].name, assignmentRef[T](&fields[i])
	}
}

// assignments validates the shape before a malformed update can reach a hook.
func assignments[T any](change Change[T], filterArgs int) ([]string, []any, error) {
	if missingInput(change) {
		return nil, nil, errors.New("missing change")
	}
	var cols []string
	var args []any
	switch fields := change.(type) {
	case Assignment[T]:
		// Unpooled keyed writes need only their original single filter slot.
		buffer := new(struct {
			column [1]string
			value  [2]any
		})
		buffer.column[0], buffer.value[0] = fields.name, change
		return buffer.column[:], buffer.value[:1], nil
	case changes[T]:
		// Leave room for the current predicates. Policies can add more during execution.
		cols, args = make([]string, len(fields)), make([]any, len(fields), len(fields)+filterArgs)
		fields.bind(cols, args)
	default:
		cols, args = change.Assignments(nil)
	}
	if len(cols) == 0 || len(args) != len(cols) {
		return nil, nil, errors.New("invalid change")
	}
	return cols, args, nil
}

// Delete requires an explicit filter.
func (q Query[T]) Delete(ctx context.Context) (int64, error) {
	if col := q.model.Deleted; col != "" {
		return modifyRows(ctx, &q, "delete", []string{col}, []any{time.Now().UTC()})
	}
	return modifyRows(ctx, &q, "delete", nil, nil)
}

// modifyRows uses the caller's private query copy and publishes the affected count before commit.
func modifyRows[T any](ctx context.Context, q *Query[T], op string, cols []string, values []any) (int64, error) {
	return modifyLocalRowsChecked(ctx, q, op, cols, values, countRows, borrowedBindings)
}

type writeExpectation uint8

const (
	countRows writeExpectation = iota
	requireRow
	requireRevision
)

// modifyRowsChecked resolves missing keys and conflicts before success hooks or commit.
func modifyRowsChecked[T any](ctx context.Context, q Query[T], op string, cols []string, values []any, expect writeExpectation, binding changeBinding) (int64, error) {
	return modifyLocalRowsChecked(ctx, &q, op, cols, values, expect, binding)
}

// modifyLocalRowsChecked keeps policy and routing changes in the caller's private query copy.
func modifyLocalRowsChecked[T any](ctx context.Context, q *Query[T], op string, cols []string, values []any, expect writeExpectation, binding changeBinding) (int64, error) {
	if err := checkLocalWrite(q, true); err != nil {
		return 0, err
	}
	if q.predicateScope() == "all" {
		return 0, errors.New("write requires a restrictive predicate")
	}
	q.deletedOnly = op == "restore"
	// MySQL reports changed rows. Lock the match first so an unchanged value
	// cannot be mistaken for a missing row or a concurrent insert.
	lock := expect == requireRow && q.db.cfg.Dialect == MySQL
	var n int64
	err := q.db.runBound(ctx, q.model.Name, op, true, lock && q.db.tx == nil, &q.single, func(ctx context.Context, d DB, e *Event) error {
		if err := secureLocalQuery(ctx, q, d, true); err != nil {
			return err
		}
		name, err := d.tableName(q.model.Name)
		if err != nil {
			return err
		}
		if lock {
			if err := lockRow(ctx, *q, d.quotedName(name)); err != nil {
				return err
			}
		}
		if err := changeLocalTable(ctx, q, e, name, op, cols, values, binding); err != nil {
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
	width := 0
	if q.model != nil && q.model.ID != nil {
		width = len(q.model.Columns) - 1
		if q.model.InsertColumns != nil {
			width = len(q.model.InsertColumns)
		}
	}
	rows, buf := rowBuffer[T](width)
	rows[0] = *row
	if err := insertRows(ctx, &q, rows, false, nil, privateInsertRows, buf); err != nil {
		return err
	}
	*row = rows[0]
	return nil
}

// InsertMany retains input order without assuming consecutive generated IDs.
func (q Query[T]) InsertMany(ctx context.Context, rows []T) error {
	return insertRows(ctx, &q, rows, false, nil, borrowedInsertRows, nil)
}

// insertOwnership distinguishes caller records from staging slices created by single-row APIs.
type insertOwnership uint8

const (
	borrowedInsertRows insertOwnership = iota
	privateInsertRows
)

// insertRows keeps optional readback inside the create transaction and hook boundary.
func insertRows[T any](ctx context.Context, q *Query[T], rows []T, reload bool, required []Constraint, ownership insertOwnership, buf []any) error {
	if err := checkLocalWrite(q, false); err != nil || len(rows) == 0 {
		return err
	}
	hooks := q.hasCreateHooks()
	var decode func(*T) error
	var decodeIDs func([]T) error
	if !reload || hooks {
		decode, decodeIDs = q.model.insertDecoder(required)
	}
	var decoded []T
	if !hooks && decode != nil {
		decoded = slices.Clone(rows)
		for i := range decoded {
			if err := decode(&decoded[i]); err != nil {
				return err
			}
		}
	}
	if q.model.ID == nil && !hooks && !reload {
		if err := insertBatch(ctx, *q, rows); err != nil {
			return err
		}
		copy(rows, decoded)
		return nil
	}
	pending := rows
	if ownership == borrowedInsertRows {
		pending = slices.Clone(rows)
	}
	if hooks {
		dest := make([]any, len(q.model.Columns))
		for i := range pending {
			isolateHookFields(q.model, &pending[i], dest)
		}
	}
	for i := range pending {
		if q.model.ID != nil && *q.model.ID(&pending[i]) != 0 {
			return errors.New("expected unset key")
		}
	}
	err := q.db.run(ctx, q.model.Name, "create", true, len(rows) > 1 || hooks || reload || decodeIDs != nil, func(ctx context.Context, d DB, e *Event) error {
		if err := secureLocalQuery(ctx, q, d, true); err != nil {
			return err
		}
		for _, r := range required {
			q.rules = append(q.rules, r)
			*q = q.Where(r.Column+" = ?", r.Value)
		}
		physical, err := d.tableName(q.model.Name)
		if err != nil {
			return err
		}
		if len(pending) > 1 && !hooks && !d.mysqlBatches() {
			done, err := insertGenerated(ctx, *q, d, d.quotedName(physical), pending)
			if err != nil {
				return err
			}
			if done {
				e.Rows = int64(len(pending))
				if decodeIDs != nil {
					return decodeIDs(pending)
				}
				return nil
			}
		}
		returning := q.model.ID != nil && d.cfg.Dialect != MySQL
		query, err := q.singleInsert(physical, returning)
		if err != nil {
			return err
		}
		if len(pending) > 1 && !hooks && d.mysqlBatches() && len(q.model.insertColumns()) != 0 {
			if err := mysqlKeys(ctx, *q, d, query, pending); err != nil {
				return err
			}
			e.Rows = int64(len(pending))
			if decodeIDs != nil {
				return decodeIDs(pending)
			}
			return nil
		}
		width := len(q.model.insertColumns())
		var args []any
		if width == len(buf) && buf != nil {
			args = buf
		} else {
			args = make([]any, width)
		}
		exec := d.executeChange
		if d.cfg.Dialect == MySQL && len(rows) > 1 {
			stmt, err := d.prepareBatch(ctx, query)
			if err != nil {
				return err
			}
			defer stmt.Close()
			exec = func(ctx context.Context, _ string, a ...any) (sql.Result, error) { return stmt.ExecContext(ctx, a...) }
		}
		for i := range pending {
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
			// Related fields are logical values, including changes made by BeforeCreate.
			for _, r := range required {
				pos := slices.Index(q.model.insertColumns(), r.Column)
				args[pos] = scannedArgument(args[pos])
			}
			if err := q.encodeInsert(args); err != nil {
				return err
			}
			if !returning {
				result, err := d.execSQL(ctx, exec, query, args...)
				if err != nil {
					return err
				}
				if err := insertResult(result, id); err != nil {
					return err
				}
			} else if err := d.scanRow(ctx, query, args, id); err != nil {
				return err
			}
			var generated int64
			if reload && id != nil {
				generated = *id
			}
			if decodeIDs != nil {
				if err := decodeIDs(pending[i : i+1]); err != nil {
					return err
				}
			}
			if hooks {
				if decode != nil {
					if err := decode(row); err != nil {
						return err
					}
				}
				var key int64
				var assigned []any
				if id != nil && len(q.model.Keys) < 2 {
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
				if assigned != nil {
					if err := q.model.checkIdentity(row, assigned); err != nil {
						return err
					}
				} else if id != nil && *id != key {
					return errors.New("hook changed assigned key")
				}
			}
			e.Rows++
			if reload {
				return reloadInserted(ctx, *q, d.quotedName(physical), row, args, generated, e, required)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if decoded != nil {
		for i := range pending {
			*q.model.ID(&decoded[i]) = *q.model.ID(&pending[i])
		}
		copy(rows, decoded)
	} else if ownership == borrowedInsertRows {
		copy(rows, pending)
	}
	return nil
}

// insertResult checks for an ignored insert before trusting the connection's last key.
func insertResult(result sql.Result, id *int64) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("missing generated row")
	}
	if id != nil {
		*id, err = result.LastInsertId()
	}
	return err
}

// insertInto reuses a single resolved table name throughout a batch.
func insertInto[T any](model *Model[T], d DB, name string, n int, suffix string) (string, error) {
	return d.insertSQL(name, model.insertColumns(), model.ID != nil, n, suffix)
}

// insertSQL renders the exact column list already checked for reuse.
func (d DB) insertSQL(name string, cols []string, generated bool, n int, suffix string) (string, error) {
	if len(cols) == 0 {
		if n != 1 || !generated {
			return "", errors.New("default insert requires one generated-key row")
		}
		if d.cfg.Dialect == MySQL {
			return "INSERT INTO " + name + " () VALUES ()" + suffix, nil
		}
		return "INSERT INTO " + name + " DEFAULT VALUES" + suffix, nil
	}
	var b strings.Builder
	width := 2
	if d.cfg.Dialect == Postgres {
		width = 6
	}
	b.Grow(24 + len(name) + columnWidth(cols) + n*(width*len(cols)+2) + len(suffix))
	b.WriteString("INSERT INTO ")
	b.WriteString(name)
	b.WriteString(" (")
	if err := d.writeColumns(&b, cols); err != nil {
		return "", err
	}
	b.WriteString(") VALUES ")
	var tuple string
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
			if tuple != "" {
				b.WriteString(tuple)
				continue
			}
		}
		start := b.Len()
		b.WriteByte('(')
		for j := range cols {
			if j > 0 {
				b.WriteByte(',')
			}
			d.writeParam(&b, i*len(cols)+j+1)
		}
		b.WriteByte(')')
		// Only PostgreSQL needs fresh parameter numbers for each row.
		if n > 1 && d.cfg.Dialect != Postgres {
			tuple = b.String()[start:]
		}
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
	if q.hasCreateHooks() {
		return errors.New("row hooks require InsertMany")
	}
	width := len(q.model.insertColumns())
	if width == 0 && q.model.ID == nil || width > 900 {
		return errors.New("unsupported row width")
	}
	for i := range rows {
		if q.model.ID != nil && *q.model.ID(&rows[i]) != 0 {
			return errors.New("batch requires unset keys")
		}
	}
	size := 1
	if width > 0 {
		size = min(128, 900/width, len(rows))
	}
	// A plain InnoDB insert fails as one statement. PostgreSQL needs a savepoint
	// after a statement error and SQLite triggers can silently skip a row.
	// DB.run still encloses any before or after hooks in a transaction.
	atomic := q.db.cfg.Dialect != MySQL || len(rows) > size
	return q.db.run(ctx, q.model.Name, "create", true, atomic, func(ctx context.Context, d DB, e *Event) error {
		q, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		physical, err := d.tableName(q.model.Name)
		if err != nil {
			return err
		}
		// Leave the single-row plan available for RETURNING on generated-key models.
		var table, query string
		if len(rows) == 1 && (q.model.ID == nil || d.cfg.Dialect == MySQL) {
			query, err = q.singleInsert(physical, false)
			if err != nil {
				return err
			}
		} else {
			table = d.quotedName(physical)
		}
		args := make([]any, size*width)
		for chunk := range slices.Chunk(rows, size) {
			if query == "" || len(chunk) != size {
				var err error
				query, err = insertInto(q.model, d, table, len(chunk), "")
				if err != nil {
					return err
				}
			}
			for i := range chunk {
				values := args[i*width : (i+1)*width]
				q.model.Values(&chunk[i], values)
				if err := encodeInsert(q, values); err != nil {
					return err
				}
			}
			values := args[:len(chunk)*width]
			if d.cfg.Dialect == MySQL && len(chunk) > 1 && mysqlMayBindNull(values) {
				err = mysqlNullableBatch(ctx, d, q.model, table, query, values)
			} else {
				err = execBatch(ctx, d, query, values, len(chunk))
			}
			if err != nil {
				return err
			}
			e.Rows += int64(len(chunk))
		}
		return nil
	})
}

// execBatch rejects statements that silently skip input rows.
func execBatch(ctx context.Context, d DB, query string, args []any, size int) error {
	result, err := d.execSQL(ctx, d.conn().ExecContext, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(size) {
		return errors.New("incomplete batch")
	}
	return nil
}

// changeBinding distinguishes reusable inputs from private buffers and encoded storage values.
type changeBinding uint8

const (
	borrowedBindings changeBinding = iota
	ownedBindings
	storedBindings
)

// changeBindingFor permits mutation only for private slices created by internal changes.
func changeBindingFor[T any](change Change[T]) changeBinding {
	switch change.(type) {
	case Assignment[T], changes[T]:
		return ownedBindings
	}
	return borrowedBindings
}

// changeTable uses the validated physical name selected before locks and callbacks.
// Quoting directly into new statements avoids rebuilding the name on a plan hit.
func changeTable[T any](ctx context.Context, q Query[T], e *Event, name, op string, cols []string, values []any, binding changeBinding) error {
	return changeLocalTable(ctx, &q, e, name, op, cols, values, binding)
}

// typedAssignment reads either a single replacement or an immutable entry in Changes.
func typedAssignment[T any](value any) (Assignment[T], bool) {
	if pointer, ok := value.(assignmentRef[T]); ok {
		return *pointer, true
	}
	field, ok := value.(Assignment[T])
	return field, ok
}

// execFilteredChange checks the current visibility rules before binding each
// replacement. A matching SQL shape does not establish write permission.
func execFilteredChange[T any](ctx context.Context, q *Query[T], e *Event, plan *filterPlan, cols []string, values []any, filters []predicate) error {
	for i, col := range cols {
		if protectedColumn(*q, col) || !q.model.writable(col) {
			return q.model.updateColumnError(col)
		}
		field, _ := typedAssignment[T](values[i])
		values[i] = scannedArgument(field.value)
	}
	return execChange(ctx, q.db, e, plan.text, plan.bind(values, filters))
}

// changeLocalTable borrows the execution-local query to avoid copying its immutable description.
func changeLocalTable[T any](ctx context.Context, q *Query[T], e *Event, name, op string, cols []string, values []any, binding changeBinding) error {
	d := q.db
	slot, field := q.changeSlot(op, cols, values)
	if slot != nil {
		f := q.firstFilter()
		if plan := slot.Load(); plan.matches(d, name, f.column, field.name, nil) {
			if len(cols) == 0 {
				return execChange(ctx, d, e, plan.text, slices.Clip(f.args))
			}
			if !protectedColumn(*q, field.name) && q.model.writable(field.name) {
				if binding == ownedBindings {
					values[0] = scannedArgument(field.value)
					return execChange(ctx, d, e, plan.text, append(values, f.args[0]))
				}
				return execChange(ctx, d, e, plan.text, []any{scannedArgument(field.value), f.args[0]})
			}
		}
	}
	filters := predicates(*q)
	var filtered *atomic.Pointer[filterPlan]
	if slot == nil {
		filtered = filteredChangeSlot(q, op, cols, values, binding)
	}
	if filtered != nil {
		if plan := filtered.Load(); plan != nil && plan.matches(q, d, name, cols, filters) {
			return execFilteredChange(ctx, q, e, plan, cols, values, filters)
		}
	}
	var bound []any
	var b strings.Builder
	b.Grow(34 + len(name) + 2*columnWidth(cols))
	if op == "delete" && len(cols) == 0 {
		b.WriteString("DELETE FROM ")
		d.writeQuotedIdentifier(&b, name)
	} else {
		b.WriteString("UPDATE ")
		d.writeQuotedIdentifier(&b, name)
		b.WriteString(" SET ")
		for i, col := range cols {
			if protectedColumn(*q, col) || op == "update" && !q.model.writable(col) {
				return q.model.updateColumnError(col)
			}
			if slices.Contains(cols[:i], col) {
				return fmt.Errorf("update assigns %s more than once", col)
			}
			if i > 0 {
				b.WriteByte(',')
			}
			if err := d.writeIdentifier(&b, col); err != nil {
				return err
			}
			b.WriteByte('=')
			value := values[i]
			field, typed := typedAssignment[T](value)
			if typed {
				if field.model == nil || field.model != q.model || field.name != col {
					return errColumn
				}
				value = field.value
			}
			step, add := value.(increment)
			if add {
				if typed && !q.model.numeric(col) {
					return errors.New("expected numeric column")
				}
				if err := d.writeIdentifier(&b, col); err != nil {
					return err
				}
				b.WriteByte('+')
				value = step.delta
			}
			codec, transform := q.model.Storage[col]
			arg := value
			if !transform {
				arg = scannedArgument(value)
			}
			if transform && binding != storedBindings {
				if add {
					return errStoredExpression
				}
				var err error
				codec, err = codec.resolve(d.cfg)
				if err != nil {
					return err
				}
				arg, err = codec.encode(arg)
				if err != nil {
					return fmt.Errorf("orm: %s.%s: %w", q.model.Name, col, err)
				}
			}
			if transform || typed || add || reflect.TypeOf(arg) != reflect.TypeOf(value) {
				// Change implementations may lend the same arguments to several writes.
				if bound == nil {
					if binding == ownedBindings {
						bound = values
					} else {
						bound = make([]any, len(values), len(values)+filterArgCount(filters))
						copy(bound, values)
					}
				}
				bound[i] = arg
			}
			d.writeParam(&b, i+1)
		}
	}
	if bound == nil {
		bound = slices.Clip(values)
	}
	args, err := writeWhere(ctx, d, &b, filters, bound)
	if err != nil {
		return err
	}
	if slot != nil {
		remember(slot, d, name, filters[0].column, field.name, nil, b.String())
	} else if filtered != nil && filtered.Load() == nil {
		rememberFilters(filtered, q, d, name, cols, filters, b.String(), len(args))
	}
	return execChange(ctx, d, e, b.String(), args)
}

// execChange preserves logging and affected-row checks on both compilation paths.
func execChange(ctx context.Context, d DB, e *Event, text string, args []any) error {
	result, err := d.execSQL(ctx, d.executeChange, text, args...)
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
