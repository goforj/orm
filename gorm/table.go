// Package orm maps plain Go records to explicit GORM projections and writes.
package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Source resolves the connection for an operation, including a transaction carried by its context.
type Source func(context.Context) (*gorm.DB, error)

// Transaction runs operations using the callback context on the same database transaction.
type Transaction func(context.Context, func(context.Context) error) error

// scopeKey keeps separately bound stores from consuming one another's transactions.
type scopeKey struct{ db *gorm.DB }

// Bind adapts a GORM pool to the same context-scoped contract as GoForj Connections.
func Bind(db *gorm.DB) (Source, Transaction) {
	key := &scopeKey{db: db}
	resolve := func(ctx context.Context) (*gorm.DB, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if tx, ok := ctx.Value(key).(*gorm.DB); ok {
			return tx, nil
		}
		return db, nil
	}
	within := func(ctx context.Context, work func(context.Context) error) error {
		if ctx.Value(key) != nil {
			return errors.New("orm: transaction already active")
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return work(context.WithValue(ctx, key, tx))
		})
	}
	return resolve, within
}

// atomicWrite keeps savepoint rollback usable when a statement cancels inside a caller transaction.
func atomicWrite(ctx context.Context, db *gorm.DB, work func(*gorm.DB) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, nested := db.Statement.ConnPool.(gorm.TxCommitter)
	control := ctx
	if nested {
		// The caller owns the transaction lifetime. A canceled operation must still undo its writes.
		control = context.WithoutCancel(ctx)
	}
	session := db.WithContext(control)
	session.Config.DisableNestedTransaction = false
	if !nested {
		return session.Transaction(work)
	}
	return session.Transaction(func(tx *gorm.DB) error {
		if err := work(tx.WithContext(ctx)); err != nil {
			return err
		}
		return ctx.Err()
	})
}

// isMySQL selects MySQL's offset, identity and affected-row rules through the active dialector.
func isMySQL(db *gorm.DB) bool { return db.Dialector.Name() == "mysql" }

// isPostgres selects PostgreSQL's null ordering, key retrieval and conflict rules.
func isPostgres(db *gorm.DB) bool { return db.Dialector.Name() == "postgres" }

// columnMap supplies scanning and write values without inspecting the domain struct.
type columnMap[M any] struct {
	behavior columnBehavior
	numeric  bool
	name     string
	dest     func(*M) any
	value    func(*M) any
}

// insertValue starts new records as active even when the database supplies a timestamp default.
func (c columnMap[M]) insertValue(row *M) any {
	if c.behavior == lifecycleColumn {
		return nil
	}
	return c.value(row)
}

// layout is assembled once when the generated store is constructed.
type layout[M any] struct {
	deleted  string
	compound *compoundKey
	db       *gorm.DB
	name     string
	cols     []columnMap[M]
	updates  []updateMapping
	source   Source
	store    *Source
}

// column resolves a mapped name without copying the column's scan and write functions.
func (t *layout[M]) column(name string) *columnMap[M] {
	for i := range t.cols {
		if t.cols[i].name == name {
			return &t.cols[i]
		}
	}
	return nil
}

// hasColumn checks caller-supplied SQL names against the model's scalar mapping.
func (t *layout[M]) hasColumn(name string) bool { return t.column(name) != nil }

// columnBehavior records which values the database can supply for a mapped column.
type columnBehavior uint8

const (
	ordinaryColumn columnBehavior = iota
	generatedColumn
	defaultColumn
	lifecycleColumn
)

// writable rejects unmapped and computed columns in explicit writes.
func (t *layout[M]) writable(name string) bool {
	c := t.column(name)
	return c != nil && (c.behavior == ordinaryColumn || c.behavior == defaultColumn)
}

// Column binds an identifier to exactly one model and value type.
type Column[M, V any] struct {
	table *layout[M]
	name  string
	ref   func(*M) *V
}

// Predicate keeps filters on the table where the column was declared.
type Predicate[M any] struct {
	owner *layout[M]
	expr  clause.Expression
	err   error
}

// Eq passes the value separately from its quoted identifier.
func (c Column[M, V]) Eq(v V) Predicate[M] {
	if c.name == "" && c.table.compound != nil {
		return Predicate[M]{owner: c.table, expr: c.table.compound.predicate(v)}
	}
	return Predicate[M]{owner: c.table, expr: clause.Eq{Column: clause.Column{Name: c.name}, Value: v}}
}

// Assignment describes an explicitly selected update, including zero and NULL.
type Assignment[M any] struct {
	owner *layout[M]
	name  string
	value any
}

// Set marks this column as part of an update.
func (c Column[M, V]) Set(v V) Assignment[M] { return Assignment[M]{c.table, c.name, v} }

// Key accepts database-generated integers and caller-assigned strings, including named Go types.
type Key interface{ ~int64 | ~string }

// assignedKey identifies columns whose value must be supplied by the application.
func assignedKey[K comparable]() bool { return reflect.TypeFor[K]().Kind() == reflect.String }

// Reader is an immutable query with a typed primary key.
type Reader[M any, K comparable] struct {
	layout     *layout[M]
	key        Column[M, K]
	predicates []Predicate[M]
	includes   []Relation[M]
	limit      *int
	offset     *int
	order      []clause.OrderByColumn
}

// Table exposes key-scoped writes alongside the read API.
type Table[M any, K comparable] struct{ Reader[M, K] }

// Define starts a mapping for a generated integer key or a caller-assigned string key.
func Define[M any, K Key](s Source, table, key string, ref func(*M) *K) Table[M, K] {
	t := Table[M, K]{Reader[M, K]{layout: &layout[M]{name: table, source: s}}}
	t.key = Field(t, key, ref)
	return t
}

// DefineInStore binds generated tables to the same per-store connection resolver and identity.
func DefineInStore[M any, K Key](source *Source, table, key string, ref func(*M) *K) Table[M, K] {
	t := Define(*source, table, key, ref)
	t.layout.store = source
	return t
}

// Primary returns the table's typed ID column.
func (t Table[M, K]) Primary() Column[M, K] { return t.key }

// Field adds one mapped scalar during store construction.
func Field[M any, K comparable, V any](t Table[M, K], name string, ref func(*M) *V) Column[M, V] {
	return mapField(t, name, ref, ordinaryColumn)
}

// GeneratedField maps a database-computed value for reads and excludes it from writes.
func GeneratedField[M any, K comparable, V any](t Table[M, K], name string, ref func(*M) *V) Column[M, V] {
	return mapField(t, name, ref, generatedColumn)
}

// DefaultField maps a writable column that InsertWithDefaults can leave to the database.
func DefaultField[M any, K comparable, V any](t Table[M, K], name string, ref func(*M) *V) Column[M, V] {
	return mapField(t, name, ref, defaultColumn)
}

// mapField keeps scan destinations and write behavior on the same scalar mapping.
func mapField[M any, K comparable, V any](t Table[M, K], name string, ref func(*M) *V, behavior columnBehavior) Column[M, V] {
	if t.layout.hasColumn(name) {
		panic("orm: duplicate column " + name)
	}
	typ := reflect.TypeFor[V]()
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	kind := typ.Kind()
	t.layout.cols = append(t.layout.cols, columnMap[M]{
		behavior: behavior,
		name:     name,
		numeric:  kind >= reflect.Int && kind <= reflect.Float64,
		dest:     func(m *M) any { return scanDestination(ref(m)) },
		value:    func(m *M) any { return *ref(m) },
	})
	return Column[M, V]{t.layout, name, ref}
}

// Where adds a model-typed restriction.
func (q Reader[M, K]) Where(p Predicate[M]) Reader[M, K] {
	q.predicates = append(slices.Clip(q.predicates), p)
	return q
}

// With explicitly loads an association for the selected batch.
func (q Reader[M, K]) With(r Relation[M]) Reader[M, K] {
	q.includes = mergeRelations(q.includes, []Relation[M]{r})
	return q
}

// Limit caps the selected root rows after ordering. A negative limit removes the cap.
func (q Reader[M, K]) Limit(n int) Reader[M, K] {
	q.limit = &n
	return q
}

// Offset skips root rows after ordering. Zero and negative offsets start at the first row.
func (q Reader[M, K]) Offset(n int) Reader[M, K] {
	q.offset = &n
	return q
}

// page applies the window to the private statement returned by filteredTable.
func (q Reader[M, K]) page(db *gorm.DB) *gorm.DB {
	if q.limit != nil {
		db = db.Limit(*q.limit)
	}
	if q.offset != nil {
		db = db.Offset(*q.offset)
		// MySQL requires LIMIT when OFFSET appears, even for an otherwise unbounded page.
		if *q.offset > 0 && isMySQL(db) && (q.limit == nil || *q.limit < 0) {
			db = db.Limit(math.MaxInt)
		}
	}
	return db
}

// All returns the ordered root records with their requested associations, using the primary key to resolve ties.
func (q Reader[M, K]) All(ctx context.Context) ([]M, error) {
	rows, _, err := q.readPage(ctx, 0, plainRead)
	return rows, err
}

// RootSQL builds the parameterized SELECT used by All, without reading rows.
// Preloads need the returned keys and are excluded. GORM row callbacks run in dry-run mode.
// Arguments can contain sensitive values. SQL literals supplied by the caller remain visible.
func (q Reader[M, K]) RootSQL(ctx context.Context) (string, []any, error) {
	_, query, err := q.rootSelect(ctx)
	if err != nil {
		return "", nil, err
	}
	// Rows reports an unsupported cursor in dry-run mode. Run its builder directly instead.
	dry := query.Session(&gorm.Session{DryRun: true, Logger: logger.Discard}).Set("rows", true)
	result := dry.Callback().Row().Execute(dry)
	if result.Error != nil {
		return "", nil, result.Error
	}
	return result.Statement.SQL.String(), slices.Clone(result.Statement.Vars), nil
}

// rootSelect keeps the original connection for preloads and builds the root statement on a separate session.
func (q Reader[M, K]) rootSelect(ctx context.Context) (source, query *gorm.DB, err error) {
	source, err = q.layout.source(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := q.validateIncludes(); err != nil {
		return nil, nil, err
	}
	query, err = selectRows(ctx, source, q.layout, q.key.name, q.predicates, q.order)
	if err != nil {
		return nil, nil, err
	}
	return source, q.page(query), nil
}

// readPage removes the extra cursor row before loading any relationships.
func (q Reader[M, K]) readPage(ctx context.Context, visible int, mode pageMode) ([]M, bool, error) {
	db, query, err := q.rootSelect(ctx)
	if err != nil {
		return nil, false, err
	}
	mode.guardWindow(query)
	rows, err := q.layout.scanInto(query, []M{})
	if err != nil {
		return nil, false, err
	}
	more := visible > 0 && len(rows) > visible
	if more {
		clear(rows[visible:])
		rows = rows[:visible:visible]
	}
	if err := q.loadRelations(ctx, db, rows); err != nil {
		return nil, false, err
	}
	return rows, more, nil
}

// validateIncludes rejects invalid bindings before issuing any reads.
func (q Reader[M, K]) validateIncludes() error {
	for _, r := range q.includes {
		if r == nil {
			return errors.New("orm: nil preload")
		}
		if r.owner() != q.layout {
			return errors.New("orm: relation belongs to another table")
		}
	}
	return nil
}

// loadRelations isolates child clauses while retaining the caller's transaction and visibility settings.
func (q Reader[M, K]) loadRelations(ctx context.Context, db *gorm.DB, rows []M) error {
	if len(q.includes) == 0 {
		return nil
	}
	child := readSession(ctx, db, true)
	child.Statement.Unscoped = db.Statement.Unscoped
	db.Statement.Settings.Range(func(k, v any) bool { child.Statement.Settings.Store(k, v); return true })
	for _, r := range q.includes {
		if err := r.load(ctx, child, rows); err != nil {
			return err
		}
	}
	return nil
}

// First returns the first row of the ordered page with its selected relationships.
func (q Reader[M, K]) First(ctx context.Context) (M, error) {
	if q.limit == nil || *q.limit != 0 {
		q = q.Limit(1)
	}
	return firstRow(q.All(ctx))
}

// firstRow preserves the missing-record contract for single-record reads.
func firstRow[M any](rows []M, err error) (M, error) {
	var zero M
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 {
		return zero, gorm.ErrRecordNotFound
	}
	return rows[0], nil
}

// Count returns the number of matching root records before ordering, pagination and eager loading.
func (q Reader[M, K]) Count(ctx context.Context) (int64, error) {
	return q.count(ctx, plainRead)
}

// count protects the unpaged total when paired with a windowed query.
func (q Reader[M, K]) count(ctx context.Context, mode pageMode) (int64, error) {
	db, err := q.rootFilter(ctx)
	if err != nil {
		return 0, err
	}
	mode.guardWindow(db)
	var count int64
	err = db.Count(&count).Error
	return count, err
}

// Exists reports whether any root record matches the filters, ignoring pagination and eager loading.
func (q Reader[M, K]) Exists(ctx context.Context) (bool, error) {
	db, err := q.rootFilter(ctx)
	if err != nil {
		return false, err
	}
	rows, err := db.Select("1").Limit(1).Rows()
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}

// rootFilter resolves the same connection and predicates used for a full root read.
func (q Reader[M, K]) rootFilter(ctx context.Context) (*gorm.DB, error) {
	db, err := q.layout.source(ctx)
	if err != nil {
		return nil, err
	}
	return filteredTable(ctx, db, q.layout, q.predicates)
}

// ByID preserves filters and requested associations, returning GORM's usual missing-row error.
func (q Reader[M, K]) ByID(ctx context.Context, id K) (M, error) {
	return firstRow(q.Where(q.key.Eq(id)).All(ctx))
}

// hasPage checks for any explicit order or window, including a zero limit.
func (q Reader[M, K]) hasPage() bool {
	return q.limit != nil || q.offset != nil || len(q.order) > 0
}

// hasReadOptions identifies root modifiers a write cannot safely discard.
func (q Reader[M, K]) hasReadOptions() bool {
	return q.hasPage() || len(q.includes) > 0
}

// keySource keeps key operations from silently discarding a filter, limit, or preload.
func (t Table[M, K]) keySource(ctx context.Context) (*gorm.DB, error) {
	if len(t.predicates) != 0 || t.hasReadOptions() {
		return nil, errors.New("orm: key operations require an unfiltered root query")
	}
	return t.layout.source(ctx)
}

// ByIDs applies the root predicates to every key batch. Missing and filtered IDs have no map entry.
// Use All for ordered, paged or preloaded results. Each batch also binds the filter arguments.
func (t Table[M, K]) ByIDs(ctx context.Context, ids []K) (map[K]*M, error) {
	if t.hasReadOptions() {
		return nil, errors.New("orm: ByIDs cannot apply ordering, pagination or preloads")
	}
	db, err := t.layout.source(ctx)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 && len(t.predicates) > 0 {
		// Empty key batches skip selectRows, including its predicate validation.
		if _, err := filteredTable(ctx, db, t.layout, t.predicates); err != nil {
			return nil, err
		}
	}
	keys := distinctKeys(ids, func(id *K) *K { return id })
	rows, err := readKeys(ctx, db, t.key, keys, t.predicates, loadScope{})
	if err != nil {
		return nil, err
	}
	return indexRows(rows, t.key), nil
}

// indexRows points into the completed result slice so primary-key lookups need no per-row copies.
func indexRows[M any, K comparable](rows []M, c Column[M, K]) map[K]*M {
	found := make(map[K]*M, len(rows))
	for i := range rows {
		found[*c.ref(&rows[i])] = &rows[i]
	}
	return found
}

// readSession isolates the statement before binding its context. WithContext would
// clone the statement here and again on the first chained operation.
func readSession(ctx context.Context, db *gorm.DB, newDB bool) *gorm.DB {
	query := db.Session(&gorm.Session{Initialized: true, NewDB: newDB})
	if ctx != nil {
		query.Statement.Context = ctx
	}
	return query
}

// filteredTable binds the mapped table and validates each predicate against its owner.
func filteredTable[M any](ctx context.Context, db *gorm.DB, t *layout[M], ps []Predicate[M]) (*gorm.DB, error) {
	query := t.active(readSession(ctx, db, false).Table(t.name))
	if len(ps) == 0 {
		return query, nil
	}
	// Merge once so each new filter does not copy all preceding expressions.
	exprs := make([]clause.Expression, len(ps))
	for i, p := range ps {
		if p.err != nil {
			return nil, p.err
		}
		if p.owner != t || p.expr == nil {
			return nil, errors.New("orm: predicate belongs to another table")
		}
		// Match GORM Where grouping, including a single OR after an inherited scope.
		exprs[i] = clause.And(p.expr)
	}
	return query.Clauses(clause.Where{Exprs: exprs}), nil
}

// stableOrder gives root reads, keyset cursors and per-owner windows identical tie breakers.
func (t *layout[M]) stableOrder(key string, order []clause.OrderByColumn) []clause.OrderByColumn {
	terms := slices.Clip(order)
	for _, name := range t.tieBreakers(key) {
		if !slices.ContainsFunc(terms, func(term clause.OrderByColumn) bool { return term.Column.Name == name }) {
			terms = append(terms, clause.OrderByColumn{Column: clause.Column{Name: name}})
		}
	}
	return terms
}

// mappedOrder validates caller-supplied identifiers before they enter an ORDER BY clause.
func (t *layout[M]) mappedOrder(key string, order []clause.OrderByColumn) (clause.OrderBy, error) {
	for _, term := range order {
		if !t.hasColumn(term.Column.Name) {
			return clause.OrderBy{}, fmt.Errorf("orm: unknown order column %q on %s", term.Column.Name, t.name)
		}
	}
	return clause.OrderBy{Columns: t.stableOrder(key, order)}, nil
}

// ordered applies the same model order to full and projected reads.
func ordered[M any](query *gorm.DB, t *layout[M], key string, order []clause.OrderByColumn) (*gorm.DB, error) {
	terms, err := t.mappedOrder(key, order)
	if err != nil {
		return nil, err
	}
	return query.Order(terms), nil
}

// readInto appends successive key batches directly to the result and closes each cursor before the next query.
func readInto[M any](ctx context.Context, db *gorm.DB, t *layout[M], key string, ps []Predicate[M], out []M, order ...clause.OrderByColumn) ([]M, error) {
	query, err := selectRows(ctx, db, t, key, ps, order)
	if err != nil {
		return nil, err
	}
	return t.scanInto(query, out)
}

// selectRows keeps the mapped projection and deterministic ordering identical for inspection and execution.
func selectRows[M any](ctx context.Context, db *gorm.DB, t *layout[M], key string, ps []Predicate[M], order []clause.OrderByColumn) (*gorm.DB, error) {
	query, err := filteredTable(ctx, db, t, ps)
	if err != nil {
		return nil, err
	}
	return ordered(query.Clauses(clause.Select{Columns: t.columns()}), t, key, order)
}

// columns keeps the SQL projection in the same order as the scan destinations.
func (t *layout[M]) columns() []clause.Column {
	cols := make([]clause.Column, len(t.cols))
	for i, c := range t.cols {
		cols[i] = clause.Column{Name: c.name}
	}
	return cols
}

// pageCapacity returns the first reservation and the ceiling for explicit growth.
// Beyond the ceiling, actual row counts drive further allocation.
func pageCapacity[M any](query *gorm.DB) (int, int) {
	window, _ := query.Statement.Clauses["LIMIT"].Expression.(clause.Limit)
	if window.Limit == nil || *window.Limit <= 0 {
		return 0, 0
	}
	limit := *window.Limit
	const initialBytes = 16 << 10
	const pageBytes = 4 << 20
	width := max(1, int(reflect.TypeFor[M]().Size()))
	initial := min(limit, 128, max(1, initialBytes/width))
	// A very large limit is a poor predictor of the number of rows returned.
	if limit > pageBytes/width {
		return initial, initial
	}
	// Align growth with the limit to avoid one last large copy for a few rows.
	n := limit
	for n > initial {
		n = n/2 + n%2
	}
	return n, limit
}

// scanInto applies the same model codecs to plain and ranked reads.
func (t *layout[M]) scanInto(query *gorm.DB, out []M) ([]M, error) {
	return t.scanGroups(query, out, nil)
}

// scanGroups allows terminal relationships to copy complete blocks before reusing their storage.
func (t *layout[M]) scanGroups(query *gorm.DB, out []M, flush func([]M)) ([]M, error) {
	dest := make([]any, len(t.cols))
	return scanBlocks(query, out, flush, func(rows *sql.Rows, row *M) error {
		return t.scanRow(rows, row, dest)
	})
}

// scanRow binds every destination again because a codec can depend on the current record.
func (t *layout[M]) scanRow(rows *sql.Rows, row *M, dest []any) error {
	for i, c := range t.cols {
		dest[i] = c.dest(row)
	}
	return rows.Scan(dest...)
}

// scanEach reuses a scratch row for consumers that copy the values they need before advancing.
func (t *layout[M]) scanEach(query *gorm.DB, visit func(*M) error) error {
	rows, err := query.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	dest := make([]any, len(t.cols))
	var row, zero M
	for rows.Next() {
		row = zero
		if err := t.scanRow(rows, &row, dest); err != nil {
			return err
		}
		if err := visit(&row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// scanRows keeps cursor cleanup, error handling and bounded page growth consistent across result types.
func scanRows[M any](query *gorm.DB, out []M, scan func(*sql.Rows, *M) error) ([]M, error) {
	return scanBlocks(query, out, nil, scan)
}

// scanBlocks lets a consumer take ownership of copies while the cursor is open.
// Callers that need one contiguous result defer concatenation until the last row.
func scanBlocks[M any](query *gorm.DB, out []M, flush func([]M), scan func(*sql.Rows, *M) error) ([]M, error) {
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	capacity, limit := pageCapacity[M](query)
	// Successive key batches must not repeatedly copy their accumulated prefix.
	fresh := len(out) == 0
	const minRows = 1024
	const blockBytes = 64 << 10
	var blocks [][]M
	blockSize := 0
	for rows.Next() {
		if len(out) == cap(out) {
			switch {
			case flush != nil && len(out) >= minRows:
				flush(out)
				out = out[:0]
			case fresh && (blockSize != 0 || len(out) >= max(minRows, limit)):
				// Large unbounded reads copy each full block just once at the end.
				if blockSize == 0 {
					width := max(1, int(reflect.TypeFor[M]().Size()))
					blockSize = min(256, max(1, blockBytes/width))
				}
				blocks = append(blocks, out)
				out = make([]M, 0, blockSize)
			case len(out) < capacity:
				next := make([]M, len(out), capacity)
				copy(next, out)
				out = next
				capacity += min(capacity, limit-capacity)
			}
		}
		var zero M
		out = append(out, zero)
		row := &out[len(out)-1]
		if err := scan(rows, row); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(blocks) > 0 {
		return slices.Concat(append(blocks, out)...), nil
	}
	return out, nil
}

// Insert writes a new row, preserving its assigned string key or returning its generated integer key.
func (t Table[M, K]) Insert(ctx context.Context, row *M) error {
	return t.insert(ctx, row, nil)
}

// InsertWithDefaults omits the named defaulted columns so the database evaluates their expressions.
// Use InsertReturning when the caller needs the server-computed values immediately.
func (t Table[M, K]) InsertWithDefaults(ctx context.Context, row *M, first string, more ...string) error {
	return t.insert(ctx, row, append([]string{first}, more...))
}

// validateDefaults keeps explicit omissions limited to writable columns with a database default.
func (t Table[M, K]) validateDefaults(columns []string) error {
	for _, name := range columns {
		c := t.layout.column(name)
		if c == nil || t.primaryColumn(name) || c.behavior != defaultColumn {
			return fmt.Errorf("orm: column %q has no mapped default", name)
		}
	}
	return nil
}

// insert validates the input before issuing a single insert on the caller's connection.
func (t Table[M, K]) insert(ctx context.Context, row *M, defaults []string) error {
	if err := t.validateDefaults(defaults); err != nil {
		return err
	}
	if row == nil {
		return errors.New("orm: nil insert")
	}
	if err := t.validateInsertKey(row); err != nil {
		return err
	}
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	return t.insertRow(ctx, db, row, defaults)
}

// InsertMany writes the batch atomically and fills generated IDs only after the batch succeeds.
// IDs obtained inside a caller-owned transaction remain provisional until its commit.
func (t Table[M, K]) InsertMany(ctx context.Context, rows []M) error {
	return t.insertMany(ctx, rows, true)
}

// InsertManyWithoutIDs atomically inserts rows without copying generated keys back to the input.
// Use it for imports that can skip per-row key retrieval on SQLite and MySQL.
// Caller-assigned keys are still required. Registered create callbacks receive mapped values.
// GORM model methods such as BeforeSave do not run.
func (t Table[M, K]) InsertManyWithoutIDs(ctx context.Context, rows []M) error {
	return t.insertMany(ctx, rows, false)
}

// batchSource checks all keys before any chunk can reach the database.
func (t Table[M, K]) batchSource(ctx context.Context, rows []M) (*gorm.DB, error) {
	db, err := t.keySource(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if err := t.validateInsertKey(&rows[i]); err != nil {
			return nil, fmt.Errorf("orm: insert row %d: %w", i, err)
		}
	}
	return db, nil
}

// insertMany keeps generated keys private until the entire batch succeeds.
func (t Table[M, K]) insertMany(ctx context.Context, rows []M, returnIDs bool) error {
	db, err := t.batchSource(ctx, rows)
	if err != nil || len(rows) == 0 {
		return err
	}
	if t.layout.compound != nil || assignedKey[K]() || !returnIDs {
		return atomicWrite(ctx, db, func(tx *gorm.DB) error { return t.insertBatch(tx, rows, !returnIDs) })
	}
	ids := make([]K, len(rows))
	err = atomicWrite(ctx, db, func(tx *gorm.DB) error {
		if isPostgres(tx) && len(rows) > 1 {
			return t.insertPostgresBatch(tx, rows, ids)
		}
		// Share table setup, but clone the statement for each Create so callbacks and results stay independent.
		insert := tx.WithContext(ctx).Table(t.layout.name).Session(&gorm.Session{})
		if len(rows) > 1 && isMySQL(tx) {
			if batch := prepareMySQLBatch(tx); batch != nil {
				defer batch.close()
				insert.Statement.ConnPool = batch
			}
		}
		for i := range rows {
			if err := t.insertGenerated(insert, t.recordValues(&rows[i]), &ids[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := range rows {
		*t.key.ref(&rows[i]) = ids[i]
	}
	return nil
}

// batchSize bounds both parameter count and temporary records for multi-row writes.
func batchSize(parametersPerRow int) int {
	return min(128, max(1, 32766/max(1, parametersPerRow)))
}

// insertBatch uses multi-row statements when no generated key needs to be matched to an input.
func (t Table[M, K]) insertBatch(tx *gorm.DB, rows []M, requireAll bool) error {
	assigned := t.layout.compound != nil || assignedKey[K]()
	size := batchSize(len(t.layout.cols))
	width := 0
	for _, c := range t.layout.cols {
		if c.behavior != generatedColumn && (assigned || c.name != t.key.name) {
			width++
		}
	}
	// DEFAULT VALUES creates one row even when GORM receives a slice of empty maps.
	if !assigned && width == 0 {
		size = 1
	}
	// GORM adds @id to maps on drivers that return LastInsertId.
	if !assigned && !isPostgres(tx) {
		width++
	}
	for batch := range slices.Chunk(rows, size) {
		values := make([]map[string]any, len(batch))
		for i := range batch {
			values[i] = t.recordMap(&batch[i], width)
			if assigned {
				t.includeKey(values[i], &batch[i])
			}
		}
		result := batchStatement(tx.Table(t.layout.name), values).Create(&values)
		if result.Error != nil {
			return result.Error
		}
		// Existing assigned-key InsertMany callers may use conflict clauses that skip rows.
		if requireAll && result.RowsAffected != int64(len(batch)) {
			return fmt.Errorf("orm: inserted %d of %d rows", result.RowsAffected, len(batch))
		}
	}
	return nil
}

// batchStatement reserves statement storage from the mapped values before callbacks run.
// Callbacks can still change the columns, so the estimate never limits the actual bindings.
func batchStatement(stmt *gorm.DB, values []map[string]any) *gorm.DB {
	if len(values) < 2 {
		return stmt
	}
	n := len(values) * len(values[0])
	if n >= 1024 {
		// Wide inserts repeatedly grow both buffers. Allow for separators and
		// numbered PostgreSQL placeholders. GORM still builds the complete SQL.
		bytesPerValue := 3
		if isPostgres(stmt) {
			bytesPerValue = 7
		}
		stmt.Statement.SQL.Grow(n * bytesPerValue)
	} else if isMySQL(stmt) {
		// Reserving Vars alone slowed narrow MySQL batches.
		return stmt
	}
	stmt.Statement.Vars = slices.Grow(stmt.Statement.Vars, n)
	return stmt
}

// recordValues projects persisted scalar fields, excluding the primary key and related models.
func (t Table[M, K]) recordValues(row *M) map[string]any {
	return t.recordMap(row, len(t.layout.cols))
}

// recordMap gives each row independent storage that callbacks can keep after the batch.
func (t Table[M, K]) recordMap(row *M, width int) map[string]any {
	values := make(map[string]any, width)
	for _, c := range t.layout.cols {
		if !t.primaryColumn(c.name) && c.behavior != generatedColumn {
			values[c.name] = c.insertValue(row)
		}
	}
	return values
}

// validateInsertKey prevents accidental new identities for both generated and assigned keys.
func (t Table[M, K]) validateInsertKey(row *M) error {
	if t.layout.compound != nil {
		return nil
	}
	var zero K
	empty := *t.key.ref(row) == zero
	if assignedKey[K]() && empty {
		return errors.New("orm: insert requires a nonempty assigned ID")
	}
	if !assignedKey[K]() && !empty {
		return errors.New("orm: insert expects an unset generated ID")
	}
	return nil
}

// setGeneratedKey preserves named integer types while ordinary int64 keys use a direct assignment.
func setGeneratedKey[K comparable](dest *K, id int64) {
	if ptr, ok := any(dest).(*int64); ok {
		*ptr = id
		return
	}
	reflect.ValueOf(dest).Elem().SetInt(id)
}

// insertValues shares key ownership and explicit default omissions across single-row inserts.
func (t Table[M, K]) insertValues(row *M, defaults []string) map[string]any {
	values := t.recordValues(row)
	for _, name := range defaults {
		delete(values, name)
	}
	if t.layout.compound != nil || assignedKey[K]() {
		t.includeKey(values, row)
	}
	return values
}

// insertRow uses the write connection that owns the generated ID.
func (t Table[M, K]) insertRow(ctx context.Context, db *gorm.DB, row *M, defaults []string) error {
	values := t.insertValues(row, defaults)
	insert := db.WithContext(ctx).Table(t.layout.name)
	if t.layout.compound != nil || assignedKey[K]() {
		return insert.Create(&values).Error
	}
	return t.insertGenerated(insert, values, t.key.ref(row))
}

// insertGenerated reads one database-assigned key without assuming contiguous IDs or RETURNING order.
func (t Table[M, K]) insertGenerated(insert *gorm.DB, values map[string]any, dest *K) error {
	if isMySQL(insert) {
		result := gorm.WithResult()
		if err := insert.Clauses(result).Create(&values).Error; err != nil {
			return err
		}
		// INSERT IGNORE can succeed without inserting a row. Its zero ID cannot
		// stand in for the missing input when the batch publishes generated keys.
		if result.Result == nil || result.RowsAffected == 0 {
			return errors.New("orm: insert returned no generated ID")
		}
		id, err := result.Result.LastInsertId()
		if err != nil {
			return err
		}
		setGeneratedKey(dest, int64(id))
		return nil
	}
	result := insert.Clauses(clause.Returning{Columns: []clause.Column{{Name: t.key.name}}}).Create(&values)
	if result.Error != nil {
		return result.Error
	}
	// pgx returns the declared SQL integer width for RETURNING, even when the model ID is int64.
	switch id := values[t.key.name].(type) {
	case int16:
		setGeneratedKey(dest, int64(id))
	case int32:
		setGeneratedKey(dest, int64(id))
	case int64:
		setGeneratedKey(dest, int64(id))
	default:
		return fmt.Errorf("orm: generated key %q has type %T", t.key.name, id)
	}
	return nil
}

// Update changes only the listed columns on one primary key.
func (t Table[M, K]) Update(ctx context.Context, id K, first Assignment[M], more ...Assignment[M]) error {
	values := map[string]any{}
	for _, a := range append([]Assignment[M]{first}, more...) {
		if a.owner != t.layout || t.primaryColumn(a.name) || !t.layout.writable(a.name) {
			return errors.New("orm: invalid update column")
		}
		if _, exists := values[a.name]; exists {
			return fmt.Errorf("orm: duplicate update column %q", a.name)
		}
		values[a.name] = a.value
	}
	return t.update(ctx, id, values)
}

// update applies the validated assignments to one primary key.
func (t Table[M, K]) update(ctx context.Context, id K, values map[string]any) error {
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	db = db.WithContext(ctx)
	if !isMySQL(db) {
		return affected(t.layout.active(db.Table(t.layout.name)).Where(t.key.Eq(id).expr).Updates(values))
	}
	// Keep the row lock through the existence check when MySQL reports an unchanged value.
	return db.Session(&gorm.Session{DisableNestedTransaction: true}).Transaction(func(tx *gorm.DB) error {
		scope := t.layout.active(tx.Table(t.layout.name)).Where(t.key.Eq(id).expr)
		result := scope.Session(&gorm.Session{}).Updates(values)
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
		return lockExisting(scope)
	})
}

// lockExisting confirms that the selected unique row still exists under MySQL's write lock.
func lockExisting(scope *gorm.DB) error {
	rows, err := scope.Select("1").Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return nil
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return gorm.ErrRecordNotFound
}

// Delete removes one row, recording the deletion timestamp for models that declare one.
func (t Table[M, K]) Delete(ctx context.Context, id K) error {
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	return affected(t.layout.deleteRows(db.WithContext(ctx).Table(t.layout.name).Where(t.key.Eq(id).expr)))
}

// affected makes absent updates and deletes discoverable with errors.Is.
func affected(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
