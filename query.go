package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Model describes scalar bindings and key metadata for a mapped table.
type Model[T any] struct {
	storageChecked                bool
	Storage                       map[string]FieldStorage
	Name                          string
	Columns                       []string
	Keys, InsertColumns, Defaults []string
	Deleted                       string
	ID                            func(*T) *int64
	Bind                          func(*T, []any)
	Values                        func(*T, []any)
}

// Query stores a reusable value description without a mutable statement.
type Query[T any] struct {
	db          DB
	model       *Model[T]
	plans       *modelSQL
	prefix      *filterBlock
	filters     []predicate
	single      equalityFilter
	loads       []Load[T]
	order       string
	offset      int
	hint        int
	limit       int
	err         error
	rules       []Constraint
	lock        bool
	deletedOnly bool
	distinct    bool
	mysqlBatch  bool
	appendOnly  bool
	wait        lockWait
}

// Query binds a model to a session without acquiring a connection.
func (m *Model[T]) Query(d DB) Query[T] {
	var plans *modelSQL
	if d.mappings != nil && m != nil {
		plans = d.mappings.forTable(m.Name)
	}
	return m.query(d, plans)
}

// query shares construction with generated mappings, which supply their own SQL plans.
func (m *Model[T]) query(d DB, plans *modelSQL) Query[T] {
	return Query[T]{model: m, db: d, plans: plans, limit: -1}
}

// Limit bounds root rows before loading related records.
func (q Query[T]) Limit(n int) Query[T] {
	if n < 0 {
		q.err = errors.New("negative limit")
	}
	q.limit = n
	return q
}

// OrderByDesc appends a descending key, preserving previous tie breakers.
func (q Query[T]) OrderByDesc(col string) Query[T] { return sortQuery(q, col, true) }

// OrderBy appends an ascending mapped column.
func (q Query[T]) OrderBy(col string) Query[T] { return sortQuery(q, col, false) }

// ForUpdate requires a writer transaction so locks survive the read.
func (q Query[T]) ForUpdate() Query[T] {
	if q.db.tx == nil || q.db.cfg.Dialect == SQLite {
		q.err = errors.New("locking requires a server transaction")
		return q
	}
	q.lock = true
	return q
}

// With appends typed child loaders without mutating a shared base query.
func (q Query[T]) With(paths ...Load[T]) Query[T] {
	if _, err := validateLoads(&q.db, paths); err != nil {
		q.err = err
		return q
	}
	if q.err == nil {
		q.loads, q.err = appendLoads(q.loads, paths)
	}
	return q
}

// validateLoads rejects malformed descendants before the root statement is issued.
func validateLoads[P any](required *DB, paths []Load[P]) (*DB, error) {
	for _, path := range paths {
		if missingInput(path) {
			return nil, errors.New("missing relationship path")
		}
		db, err := path.loadScope()
		if err != nil {
			return nil, err
		}
		if db != nil {
			if required.cfg != nil && !required.sameSession(*db) {
				return nil, errSession
			}
			required = db
		}
	}
	return required, nil
}

// columns quotes each field from the static model mapping.
func (d DB) columns(names []string) (string, error) {
	var b strings.Builder
	b.Grow(columnWidth(names))
	err := d.writeColumns(&b, names)
	return b.String(), err
}

// columnWidth reserves space for delimiters and commas before building SQL.
func columnWidth(names []string) int {
	size := 3 * len(names)
	for _, name := range names {
		size += len(name)
	}
	return size
}

// writeColumns binds mapped projections without building a second SQL string.
func (d DB) writeColumns(b *strings.Builder, names []string) error {
	for i, n := range names {
		if i != 0 {
			b.WriteByte(',')
		}
		if err := d.writeIdentifier(b, n); err != nil {
			return err
		}
	}
	return nil
}

// selectSQL keeps row windows separate from scalar aggregates.
func selectSQL[T any](ctx context.Context, q Query[T], d DB, projection string, aggregate bool) (string, []any, error) {
	return selectWindow(ctx, &q, d, projection, aggregate, nil, nil, rowPartition{})
}

// selectFields compiles a selection with one limit across the full result.
func selectFields[T any](ctx context.Context, q Query[T], d DB, projection string, aggregate bool, cols []string, calculations []Calculation[T]) (string, []any, error) {
	return selectWindow(ctx, &q, d, projection, aggregate, cols, calculations, rowPartition{})
}

// selectWindow binds related expressions before root filters so numbered parameters follow SQL order.
func selectWindow[T any](ctx context.Context, q *Query[T], d DB, projection string, aggregate bool, cols []string, calculations []Calculation[T], partition rowPartition) (string, []any, error) {
	table, err := d.tableName(q.model.Name)
	if err != nil {
		return "", nil, err
	}
	slot := q.readSlot(d.cfg.Dialect, projection, aggregate, cols, calculations, partition)
	if slot != nil {
		f := q.firstFilter()
		if plan := slot.Load(); plan.matches(d, table, f.column, "", cols) {
			return plan.text, slices.Clip(f.args), nil
		}
	}
	filters := predicates(*q)
	planRead := q.plans != nil && (q.order != "" || len(q.filters) != 0) && !aggregate && projection == "" && !q.lock &&
		q.err == nil && q.prefix == nil && partition.column == "" && len(calculations) == 0 && q.db.cfg.Dialect == d.cfg.Dialect
	if planRead {
		if plan := q.plans.read.Load(); plan != nil {
			if plan.matches(q, d, table, cols, filters) {
				return plan.text, plan.bind(nil, filters), nil
			}
			planRead = false
		}
	}
	var b strings.Builder
	b.Grow(80 + len(projection) + columnWidth(cols))
	b.WriteString("SELECT ")
	if q.distinct {
		b.WriteString("DISTINCT ")
	}
	b.WriteString(projection)
	if err := d.writeColumns(&b, cols); err != nil {
		return "", nil, err
	}
	if partition.column != "" {
		// Both levels need the same projection, excluding the window column.
		header := b.String()
		b.WriteString(" FROM (")
		b.WriteString(header)
	}
	var args []any
	for i, calc := range calculations {
		if i > 0 || len(cols) > 0 || projection != "" {
			b.WriteByte(',')
		}
		var expr string
		expr, args, err = calc.compile(ctx, d, q.model, args)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(expr)
	}
	if partition.column != "" {
		col, err := d.quote(partition.column)
		if err != nil {
			return "", nil, err
		}
		order := q.order
		if !q.appendOnly {
			order = stableOrder(*q).order
		}
		b.WriteString(",ROW_NUMBER() OVER (PARTITION BY " + col + " ORDER BY ")
		writeOrder(&b, d, order)
		b.WriteString(") AS __orm_position")
	}
	b.WriteString(" FROM ")
	d.writeQuotedIdentifier(&b, table)
	if len(calculations) > 0 {
		b.WriteString(" AS __orm_parent")
	}
	args, err = writeWhere(ctx, q.db, &b, filters, args)
	if err != nil {
		return "", nil, err
	}
	if partition.column != "" {
		b.WriteString(") AS __orm_page WHERE __orm_position <= " + strconv.Itoa(partition.limit) + " ORDER BY __orm_position")
		return b.String(), args, nil
	}
	if !aggregate {
		if q.order != "" {
			b.WriteString(" ORDER BY ")
			writeOrder(&b, d, q.order)
		}
		writePage(&b, d, q.limit, q.offset)
		if q.lock {
			if d.tx == nil || d.cfg.Dialect == SQLite {
				return "", nil, errors.New("locking requires a server transaction")
			}
			b.WriteString(" FOR UPDATE")
			switch q.wait {
			case skipLocked:
				b.WriteString(" SKIP LOCKED")
			case noWait:
				b.WriteString(" NOWAIT")
			}
		}
	}
	if slot != nil {
		remember(slot, d, table, filters[0].column, "", cols, b.String())
	} else if planRead {
		rememberFilters(&q.plans.read, q, d, table, cols, filters, b.String(), len(args))
	}
	return b.String(), args, nil
}

// writePage shares dialect-specific unlimited offsets between model reads and grouped reports.
func writePage(b *strings.Builder, d DB, limit, offset int) {
	if limit >= 0 {
		b.WriteString(" LIMIT " + strconv.Itoa(limit))
	}
	if offset > 0 {
		if limit < 0 {
			switch d.cfg.Dialect {
			case SQLite:
				b.WriteString(" LIMIT -1")
			case MySQL:
				b.WriteString(" LIMIT 18446744073709551615")
			}
		}
		b.WriteString(" OFFSET " + strconv.Itoa(offset))
	}
}

type querySource[T any] interface{ queryHandle() Query[T] }

// queryHandle lets model wrappers participate in projections without unwrapping.
func (q Query[T]) queryHandle() Query[T] { return q }

// Project scans a narrow list before releasing the cursor to nested queries.
func Project[R, T any](ctx context.Context, source querySource[T], cols []string, bind func(*R, []any)) ([]R, error) {
	if bind == nil {
		return nil, errors.New("missing projection binding")
	}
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
	return read(ctx, &q, projection[R]{columns: cols, bind: bind}, nil, nil, nil)
}

// modelRead keeps the original mapping for nested loads separate from the
// columns a hook must preserve before the caller can group the rows.
type modelRead[T any] struct {
	model, identity *Model[T]
	loads           []Load[T]
	dest            []any
}

// finish attaches relationships before hooks run. Keeping model metadata here
// avoids instantiating the query API for each scalar projection result type.
func (source *modelRead[T]) finish(ctx context.Context, d DB, e *Event, result []T, dest []any) error {
	source.dest = dest
	for _, load := range source.loads {
		if err := load.attach(ctx, d, source.model, result); err != nil {
			return err
		}
	}
	if source.identity != nil {
		for i := range result {
			if err := afterFindRow(ctx, d, e, source.identity, &result[i]); err != nil {
				return err
			}
		}
		return nil
	}
	return afterFind(ctx, d, e, result)
}

// readModels protects the keys used to identify and attach complete rows.
// Projections can use the same Go type while omitting its key.
func readModels[T any](ctx context.Context, q Query[T], page *readWindow[T], links ...string) ([]T, error) {
	rows, _, err := readModelBindings(ctx, &q, page, links...)
	return rows, err
}

// readModelBindings exposes the completed scan destinations to the relationship
// loader so it can recognize matching key types without binding a second model.
func readModelBindings[T any](ctx context.Context, q *Query[T], page *readWindow[T], links ...string) ([]T, []any, error) {
	source := modelRead[T]{model: q.model, loads: q.loads}
	if _, hooked := any((*T)(nil)).(AfterFinder); hooked && q.err == nil && (!q.appendOnly || len(links) > 0) {
		source.identity = hookIdentity(*q, links)
	}
	rows, err := read(ctx, q, projection[T]{columns: q.model.Columns, bind: q.model.Bind}, source.finish, nil, page)
	return rows, source.dest, err
}

// hookIdentity includes relationship columns only for the current load. Even
// a keyless child needs a stable owner until attachment is complete.
func hookIdentity[T any](q Query[T], links []string) *Model[T] {
	if len(links) == 0 {
		return q.model
	}
	var keys []string
	if !q.appendOnly {
		keys = q.model.keys()
	}
	for _, col := range links {
		if !slices.Contains(keys, col) {
			keys = append(slices.Clip(keys), col)
		}
	}
	m := *q.model
	m.Keys = keys
	return &m
}

// rowBlock pairs a single model with its exact-width argument array.
type rowBlock[T, A any] struct {
	row  [1]T
	args A
}

// rowBuffer gives one record and its exact-width bindings a single allocation.
// Callers keep independent buffers for decoding and staging so retaining a
// decoder probe does not prolong the lifetime of a pending insert.
func rowBuffer[T any](width int) ([]T, []any) {
	switch width {
	case 1:
		buf := new(rowBlock[T, [1]any])
		return buf.row[:], buf.args[:]
	case 2:
		buf := new(rowBlock[T, [2]any])
		return buf.row[:], buf.args[:]
	case 3:
		buf := new(rowBlock[T, [3]any])
		return buf.row[:], buf.args[:]
	case 4:
		buf := new(rowBlock[T, [4]any])
		return buf.row[:], buf.args[:]
	case 5:
		buf := new(rowBlock[T, [5]any])
		return buf.row[:], buf.args[:]
	case 6:
		buf := new(rowBlock[T, [6]any])
		return buf.row[:], buf.args[:]
	case 7:
		buf := new(rowBlock[T, [7]any])
		return buf.row[:], buf.args[:]
	case 8:
		buf := new(rowBlock[T, [8]any])
		return buf.row[:], buf.args[:]
	default:
		return make([]T, 1), nil
	}
}

// read applies policy to the caller's private query copy and closes the cursor before child loads.
func read[R, T any](ctx context.Context, q *Query[T], fields projection[R], finish func(context.Context, DB, *Event, []R, []any) error, calculations []Calculation[T], page *readWindow[R]) ([]R, error) {
	cols, bind := fields.columns, fields.bind
	if q.err != nil {
		return nil, q.err
	}
	var result []R
	err := q.db.runBound(ctx, q.model.Name, "select", q.lock, false, &q.single, func(ctx context.Context, d DB, e *Event) error {
		if err := secureLocalQuery(ctx, q, d, false); err != nil {
			return err
		}
		var partition rowPartition
		if page != nil {
			partition = page.partition
		}
		query, args, err := selectWindow(ctx, q, d, "", false, cols, calculations, partition)
		if err != nil {
			return err
		}
		rows, err := d.modelRows(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		width := len(cols) + len(calculations)
		var dest []any
		single := page != nil && page.first && q.limit == 1
		if !single {
			// Empty lists stay non-nil without reserving the estimated page.
			result = []R{}
		}
		var binary binaryColumns
		if fields.reuse && len(q.model.Storage) == 0 {
			result, err = scanPlainReport(&rows, max(q.hint, min(256, q.limit)), width, bind)
			if err != nil {
				return err
			}
		} else {
			for rows.Next() {
				if page != nil && page.detectMore && len(result) == q.limit-1 {
					page.more = true
					if err := rows.Close(); err != nil {
						return err
					}
					break
				}
				if len(result) == 0 && !single {
					result = make([]R, 0, max(q.hint, min(256, q.limit)))
					dest = make([]any, width)
				}
				if single && len(result) == 0 {
					// A miss needs no model or scan destinations. Bind may retain
					// either, so each successful First owns fresh storage.
					result, dest = rowBuffer[R](width)
					if dest == nil {
						dest = make([]any, width)
					}
				} else {
					var zero R
					result = append(result, zero)
				}
				// A projection callback may choose different destinations on each row.
				if finish == nil {
					clear(dest)
					binary.plain = false
				}
				bind(&result[len(result)-1], dest)
				if len(q.model.Storage) > 0 {
					binary.plain = false
					q.model.bindStorage(d.cfg, cols, dest)
					for j, c := range calculations {
						if f, ok := q.model.Storage[c.storageColumn]; ok {
							codec := f.withDefaults(d.cfg)
							dest[len(cols)+j] = &storageTarget{storage: codec, target: dest[len(cols)+j]}
						}
					}
				}
				binary.bind(dest)
				if err := binary.scanMapped(&rows, dest); err != nil {
					return err
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if page != nil && page.advance != nil && len(result) > 0 && (page.more || len(result) == q.limit) {
			if err := page.advance(&result[len(result)-1]); err != nil {
				return err
			}
		}
		e.Rows = int64(len(result))
		if finish != nil && len(result) > 0 {
			return finish(ctx, d, e, result, dest)
		}
		return afterFind(ctx, d, e, result)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// scanPlainReport binds the final backing-array slot once per growth because scalar destinations cannot retain it.
func scanPlainReport[R any](rows *statementRows, capacity, width int, bind func(*R, []any)) ([]R, error) {
	result := []R{}
	var dest []any
	var slot *R
	for rows.Next() {
		if len(result) == cap(result) {
			if dest == nil {
				result = make([]R, 0, capacity)
				dest = make([]any, width)
			}
			result = slices.Grow(result, 1)
			slot = &result[:cap(result)][cap(result)-1]
			bind(slot, dest)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		result = append(result, *slot)
	}
	if len(result) < cap(result) {
		// Reslicing must preserve ordinary zero-filled spare capacity.
		var zero R
		*slot = zero
	}
	return result, nil
}

// All returns a fully attached page or a single error.
func (q Query[T]) All(ctx context.Context) ([]T, error) {
	rows, _, err := readModelBindings(ctx, &q, nil)
	return rows, err
}

// First preserves an explicit zero limit.
func (q Query[T]) First(ctx context.Context) (T, error) { return readFirst(ctx, &q) }

// readFirst applies the limit to the private receiver already owned by First or ByID.
func readFirst[T any](ctx context.Context, q *Query[T]) (T, error) {
	if q.limit != 0 {
		q.limit = 1
	}
	rows, _, err := readModelBindings(ctx, q, &readWindow[T]{first: true})
	return firstRow(rows, err)
}

// firstRow preserves execution errors and distinguishes an empty page from a zero value.
func firstRow[R any](rows []R, err error) (R, error) {
	if len(rows) > 0 {
		return rows[0], err
	}
	var zero R
	if err == nil {
		err = sql.ErrNoRows
	}
	return zero, err
}

// ByID keeps all caller predicates on a key lookup.
func (q Query[T]) ByID(ctx context.Context, id int64) (T, error) {
	if q.err != nil {
		var zero T
		return zero, q.err
	}
	keys := q.model.keys()
	if len(keys) != 1 {
		var zero T
		return zero, errors.New("incomplete key")
	}
	addKeyFilter(&q, keys[0], id)
	return readFirst(ctx, &q)
}

// Count counts the entire filtered set.
func (q Query[T]) Count(ctx context.Context) (int64, error) { return readScalar(ctx, &q, countAll, "") }

// Exists stops after the first matching row.
func (q Query[T]) Exists(ctx context.Context) (bool, error) {
	n, err := readScalar(ctx, &q, checkExists, "")
	return n != 0, err
}

// scalarMode distinguishes counting rows from counting a nullable expression.
type scalarMode uint8

const (
	countAll scalarMode = iota
	countNonNull
	countDistinct
	checkExists
)

// aggregateScope identifies the modifier to move after a count or grouping.
func aggregateScope[T any](q *Query[T]) error {
	switch {
	case q.order != "":
		return errors.New("aggregate requires an unordered query. Apply Sort only to the page")
	case q.offset != 0 || q.limit >= 0:
		return errors.New("aggregate before applying Limit or Offset")
	case len(q.loads) > 0:
		return errors.New("aggregate before loading relationships with With")
	case q.lock:
		return errors.New("aggregate cannot lock rows")
	}
	return nil
}

// readScalar rejects options that would silently change a count or a lock.
func readScalar[T any](ctx context.Context, q *Query[T], mode scalarMode, column string) (int64, error) {
	if (mode == countDistinct || mode == countNonNull && !validIdentifier(column)) && q.model.transformed(column) {
		return 0, errStoredExpression
	}
	if (mode == countNonNull || mode == countDistinct) && (q.model == nil || !mappedScalar(column, q.model.Columns)) {
		return 0, errColumn
	}
	exists := mode == checkExists
	if q.err != nil {
		return 0, q.err
	}
	if err := aggregateScope(q); err != nil {
		return 0, err
	}
	var n int64
	err := q.db.runBound(ctx, q.model.Name, "aggregate", false, false, &q.single, func(ctx context.Context, d DB, e *Event) error {
		if err := secureLocalQuery(ctx, q, d, false); err != nil {
			return err
		}
		projection := "COUNT(*)"
		if exists {
			projection = "1"
		} else if column != "" {
			var b strings.Builder
			b.WriteString("COUNT(")
			if mode == countDistinct {
				b.WriteString("DISTINCT ")
			}
			d.writeScalar(&b, column)
			b.WriteByte(')')
			projection = b.String()
		}
		query, args, err := selectWindow(ctx, q, d, projection, true, nil, nil, rowPartition{})
		if err != nil {
			return err
		}
		if exists {
			query += " LIMIT 1"
		}
		// Reuse the event's row count, but publish only a completed scan.
		// If the driver or logger panics, observers must still see zero.
		defer func() { e.Rows = n }()
		err = d.scanRow(ctx, query, args, &e.Rows)
		if exists && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		n = e.Rows
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Pluck binds a single projected column using the driver's normal conversions.
func Pluck[R, T any](ctx context.Context, q querySource[T], column string) ([]R, error) {
	return Project(ctx, q, []string{column}, func(v *R, dest []any) { dest[0] = v })
}

// stableOrder breaks ties across page boundaries without reversing explicit key directions.
func stableOrder[T any](q Query[T]) Query[T] {
keys:
	for _, key := range q.model.keys() {
		for item := range orderTerms(q.order) {
			col, _, _ := strings.Cut(item, " ")
			if col == key {
				continue keys
			}
		}
		q = q.OrderBy(key)
	}
	return q
}

// afterFind publishes complete results to callbacks only after the cursor succeeds.
func afterFind[R any](ctx context.Context, d DB, e *Event, result []R) error {
	if _, ok := any((*R)(nil)).(AfterFinder); ok {
		for i := range result {
			if err := any(&result[i]).(AfterFinder).AfterFind(ctx, d.callback(*e)); err != nil {
				return err
			}
		}
	}
	return nil
}

// afterFindRow protects model identities on reads and write readbacks.
// Projections and keyless rows have no model identity to preserve.
func afterFindRow[T any](ctx context.Context, d DB, e *Event, model *Model[T], row *T) error {
	hook, ok := any(row).(AfterFinder)
	if !ok {
		return nil
	}
	// Generated integer keys need no scan destinations or argument slices.
	if model.ID != nil && len(model.Keys) == 0 {
		id := *model.ID(row)
		if err := hook.AfterFind(ctx, d.callback(*e)); err != nil {
			return err
		}
		if *model.ID(row) != id {
			return errors.New("hook changed record identity")
		}
		return nil
	}
	keys, err := model.identity(row)
	if err != nil {
		return err
	}
	if err := hook.AfterFind(ctx, d.callback(*e)); err != nil {
		return err
	}
	return model.checkIdentity(row, keys)
}
