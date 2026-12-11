// Package orm maps plain Go records to explicit GORM projections and writes.
package orm

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

// columnMap supplies scanning and write values without inspecting the domain struct.
type columnMap[M any] struct {
	name  string
	dest  func(*M) any
	value func(*M) any
}

// layout is assembled once when the generated store is constructed.
type layout[M any] struct {
	db      *gorm.DB
	name    string
	cols    []columnMap[M]
	updates []reflect.Type
	source  Source
	store   *Source
}

// hasColumn checks caller-supplied SQL names against the model's scalar mapping.
func (t *layout[M]) hasColumn(name string) bool {
	return slices.ContainsFunc(t.cols, func(c columnMap[M]) bool { return c.name == name })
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
}

// Eq passes the value separately from its quoted identifier.
func (c Column[M, V]) Eq(v V) Predicate[M] {
	return Predicate[M]{c.table, clause.Eq{Column: clause.Column{Name: c.name}, Value: v}}
}

// Assignment describes an explicitly selected update, including zero and NULL.
type Assignment[M any] struct {
	owner *layout[M]
	name  string
	value any
}

// Set marks this column as part of an update.
func (c Column[M, V]) Set(v V) Assignment[M] { return Assignment[M]{c.table, c.name, v} }

// Reader is an immutable query with a typed primary key.
type Reader[M any, K ~int64] struct {
	layout     *layout[M]
	key        Column[M, K]
	predicates []Predicate[M]
	includes   []Relation[M]
	limit      *int
	offset     *int
	order      []clause.OrderByColumn
}

// Table exposes key-scoped writes alongside the read API.
type Table[M any, K ~int64] struct{ Reader[M, K] }

// Define starts a mapping for a database-generated 64-bit integer primary key.
func Define[M any, K ~int64](s Source, table, key string, ref func(*M) *K) Table[M, K] {
	t := Table[M, K]{Reader[M, K]{layout: &layout[M]{name: table, source: s}}}
	t.key = Field(t, key, ref)
	return t
}

// DefineInStore binds generated tables to the same per-store connection resolver and identity.
func DefineInStore[M any, K ~int64](source *Source, table, key string, ref func(*M) *K) Table[M, K] {
	t := Define(*source, table, key, ref)
	t.layout.store = source
	return t
}

// Primary returns the table's typed ID column.
func (t Table[M, K]) Primary() Column[M, K] { return t.key }

// Field adds one mapped scalar during store construction.
func Field[M any, K ~int64, V any](t Table[M, K], name string, ref func(*M) *V) Column[M, V] {
	for _, c := range t.layout.cols {
		if c.name == name {
			panic("orm: duplicate column " + name)
		}
	}
	t.layout.cols = append(t.layout.cols, columnMap[M]{name, func(m *M) any { return ref(m) }, func(m *M) any { return *ref(m) }})
	return Column[M, V]{t.layout, name, ref}
}

// Where adds a model-typed restriction.
func (q Reader[M, K]) Where(p Predicate[M]) Reader[M, K] {
	q.predicates = append(slices.Clone(q.predicates), p)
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

// page applies root pagination without modifying another branch of the query.
func (q Reader[M, K]) page(db *gorm.DB) *gorm.DB {
	root := db
	if q.limit != nil {
		root = db.Session(&gorm.Session{}).Limit(*q.limit)
	}
	if q.offset != nil {
		root = root.Session(&gorm.Session{}).Offset(*q.offset)
		// MySQL requires LIMIT when OFFSET appears, even for an otherwise unbounded page.
		if *q.offset > 0 && root.Dialector.Name() == "mysql" && (q.limit == nil || *q.limit < 0) {
			root = root.Limit(math.MaxInt)
		}
	}
	return root
}

// All returns the ordered root records with their requested associations, using the primary key to resolve ties.
func (q Reader[M, K]) All(ctx context.Context) ([]M, error) {
	db, err := q.layout.source(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range q.includes {
		if r == nil {
			return nil, errors.New("orm: nil preload")
		}
		if r.owner() != q.layout {
			return nil, errors.New("orm: relation belongs to another table")
		}
	}
	root := q.page(db)
	rows, err := read(ctx, root, q.layout, q.key.name, q.predicates, q.order...)
	if err != nil {
		return nil, err
	}
	// Child tables use the same transaction and start with their own SQL clauses.
	if len(q.includes) > 0 {
		child := db.Session(&gorm.Session{NewDB: true, Initialized: true, Context: ctx, SkipHooks: db.Statement.SkipHooks})
		child.Statement.Unscoped = db.Statement.Unscoped
		db.Statement.Settings.Range(func(k, v any) bool { child.Statement.Settings.Store(k, v); return true })
		db = child
	}
	for _, r := range q.includes {
		if err := r.load(ctx, db, rows); err != nil {
			return nil, err
		}
	}
	return rows, nil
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
	db, err := q.rootFilter(ctx)
	if err != nil {
		return 0, err
	}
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

// keySource keeps key operations from silently discarding a filter, limit, or preload.
func (t Table[M, K]) keySource(ctx context.Context) (*gorm.DB, error) {
	if len(t.predicates) != 0 || t.limit != nil || t.offset != nil || len(t.includes) != 0 || len(t.order) != 0 {
		return nil, errors.New("orm: key operations require an unfiltered root query")
	}
	return t.layout.source(ctx)
}

// ByIDs returns the records found, indexed by primary key. Missing IDs have no map entry.
func (t Table[M, K]) ByIDs(ctx context.Context, ids []K) (map[K]*M, error) {
	db, err := t.keySource(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := readKeys(ctx, db, t.key, ids, nil)
	if err != nil {
		return nil, err
	}
	found := make(map[K]*M, len(rows))
	for i := range rows {
		found[*t.key.ref(&rows[i])] = &rows[i]
	}
	return found, nil
}

// filteredTable binds the mapped table and validates each predicate against its owner.
func filteredTable[M any](ctx context.Context, db *gorm.DB, t *layout[M], ps []Predicate[M]) (*gorm.DB, error) {
	query := db.WithContext(ctx).Table(t.name)
	for _, p := range ps {
		if p.owner != t || p.expr == nil {
			return nil, errors.New("orm: predicate belongs to another table")
		}
		query = query.Where(p.expr)
	}
	return query, nil
}

// ordered appends the key when the requested columns leave ties.
func ordered[M any](query *gorm.DB, t *layout[M], key string, order []clause.OrderByColumn) (*gorm.DB, error) {
	hasKey := false
	for _, term := range order {
		if !t.hasColumn(term.Column.Name) {
			return nil, fmt.Errorf("orm: unknown order column %q on %s", term.Column.Name, t.name)
		}
		query = query.Order(term)
		hasKey = hasKey || term.Column.Name == key
	}
	if !hasKey {
		query = query.Order(clause.OrderByColumn{Column: clause.Column{Name: key}})
	}
	return query, nil
}

// read finishes scanning a cursor before a relationship uses the same connection.
func read[M any](ctx context.Context, db *gorm.DB, t *layout[M], key string, ps []Predicate[M], order ...clause.OrderByColumn) ([]M, error) {
	cols := make([]clause.Column, len(t.cols))
	for i, c := range t.cols {
		cols[i] = clause.Column{Name: c.name}
	}
	query, err := filteredTable(ctx, db, t, ps)
	if err != nil {
		return nil, err
	}
	query = query.Clauses(clause.Select{Columns: cols})
	query, err = ordered(query, t, key, order)
	if err != nil {
		return nil, err
	}
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []M{}
	dest := make([]any, len(cols))
	for rows.Next() {
		var row M
		for i, c := range t.cols {
			dest[i] = c.dest(&row)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Insert writes mapped non-key columns only and copies the database-generated ID into the record.
func (t Table[M, K]) Insert(ctx context.Context, row *M) error {
	if row == nil {
		return errors.New("orm: nil insert")
	}
	if *t.key.ref(row) != 0 {
		return errors.New("orm: insert expects an unset generated ID")
	}
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	return t.insertRow(ctx, db, row)
}

// InsertMany writes the batch atomically and fills generated IDs only after the batch succeeds.
// IDs obtained inside a caller-owned transaction remain provisional until its commit.
func (t Table[M, K]) InsertMany(ctx context.Context, rows []M) error {
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		if *t.key.ref(&rows[i]) != 0 {
			return fmt.Errorf("orm: insert row %d has a generated ID", i)
		}
	}
	ids := make([]K, len(rows))
	txDB := db.WithContext(ctx)
	// A failed batch must preserve earlier work even when the caller handles the error and commits.
	txDB.Config.DisableNestedTransaction = false
	err = txDB.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" && len(rows) > 1 {
			return t.insertPostgresBatch(tx, rows, ids)
		}
		for i := range rows {
			copy := rows[i]
			if err := t.insertRow(ctx, tx, &copy); err != nil {
				return err
			}
			ids[i] = *t.key.ref(&copy)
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

// recordValues projects persisted scalar fields, excluding the primary key and related models.
func (t Table[M, K]) recordValues(row *M) map[string]any {
	values := make(map[string]any, len(t.layout.cols))
	for _, c := range t.layout.cols {
		if c.name != t.key.name {
			values[c.name] = c.value(row)
		}
	}
	return values
}

// insertRow uses the write connection that owns the generated ID.
func (t Table[M, K]) insertRow(ctx context.Context, db *gorm.DB, row *M) error {
	values := t.recordValues(row)
	insert := db.WithContext(ctx).Table(t.layout.name)
	if db.Dialector.Name() == "mysql" {
		result := gorm.WithResult()
		if err := insert.Clauses(result).Create(&values).Error; err != nil {
			return err
		}
		if result.Result == nil {
			return errors.New("orm: insert returned no generated ID")
		}
		id, err := result.Result.LastInsertId()
		if err != nil {
			return err
		}
		*t.key.ref(row) = K(id)
		return nil
	}
	result := insert.Clauses(clause.Returning{Columns: []clause.Column{{Name: t.key.name}}}).Create(&values)
	if result.Error != nil {
		return result.Error
	}
	// pgx returns the declared SQL integer width for RETURNING, even when the model ID is int64.
	switch id := values[t.key.name].(type) {
	case int16:
		*t.key.ref(row) = K(id)
	case int32:
		*t.key.ref(row) = K(id)
	case int64:
		*t.key.ref(row) = K(id)
	default:
		return fmt.Errorf("orm: generated key %q has type %T", t.key.name, id)
	}
	return nil
}

// Update changes only the listed columns on one primary key.
func (t Table[M, K]) Update(ctx context.Context, id K, first Assignment[M], more ...Assignment[M]) error {
	values := map[string]any{}
	for _, a := range append([]Assignment[M]{first}, more...) {
		if a.owner != t.layout || a.name == t.key.name {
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
	if db.Dialector.Name() != "mysql" {
		return affected(db.Table(t.layout.name).Where(t.key.Eq(id).expr).Updates(values))
	}
	// Keep the row lock through the existence check when MySQL reports an unchanged value.
	return db.Session(&gorm.Session{DisableNestedTransaction: true}).Transaction(func(tx *gorm.DB) error {
		scope := tx.Table(t.layout.name).Where(t.key.Eq(id).expr)
		result := scope.Session(&gorm.Session{}).Updates(values)
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
		var key K
		return scope.Clauses(clause.Locking{Strength: "UPDATE"}).Select(t.key.name).Take(&key).Error
	})
}

// Delete permanently removes one row, subject to database foreign key constraints.
func (t Table[M, K]) Delete(ctx context.Context, id K) error {
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	return affected(db.WithContext(ctx).Table(t.layout.name).Where(t.key.Eq(id).expr).Delete(map[string]any{}))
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
