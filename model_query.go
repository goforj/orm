package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Query carries the root filter and selected paths for a model on a database or transaction.
type Query[M any, K comparable, Q any] struct {
	Table[M, K]
	wrap func(Query[M, K, Q]) Q
}

// Start binds a model's scalar projection to its generated fluent methods.
func Start[M any, K comparable, Q any](t Table[M, K], wrap func(Query[M, K, Q]) Q) Q {
	return wrap(Query[M, K, Q]{Table: t, wrap: wrap})
}

// PrepareQuery constructs generated queries whose only field is the embedded Query.
// As in PrepareModel, build runs once with a nil database. Each call to the returned
// function binds the generated methods to the supplied database or transaction.
func PrepareQuery[Q ~struct{ Query[M, K, Q] }, M any, K comparable](build func(*gorm.DB) Table[M, K]) func(*gorm.DB) Q {
	open := PrepareModel(build)
	wrap := func(q Query[M, K, Q]) Q { return Q{q} }
	return func(db *gorm.DB) Q {
		return Start(open(db), wrap)
	}
}

// PrepareModel builds a scalar mapping once for generated query constructors.
// The builder receives a nil database and must only declare the model and its fields.
// Each call to the returned function binds an independent table to the supplied database or transaction.
func PrepareModel[M any, K comparable](build func(*gorm.DB) Table[M, K]) func(*gorm.DB) Table[M, K] {
	template := build(nil)
	return func(db *gorm.DB) Table[M, K] {
		mapping := *template.layout
		mapping.db = db
		mapping.source = func(ctx context.Context) (*gorm.DB, error) { return db, ctx.Err() }
		// Clipping lets callers extend their own mappings without writing into shared capacity.
		mapping.cols = slices.Clip(mapping.cols)
		mapping.updates = slices.Clip(mapping.updates)
		t := template
		t.layout = &mapping
		t.key.table = &mapping
		return t
	}
}

// Model binds the primary key and table used by both root queries and association reads.
func Model[M any, K Key](db *gorm.DB, name, key string, id func(*M) *K) Table[M, K] {
	t := Define(func(ctx context.Context) (*gorm.DB, error) { return db, ctx.Err() }, name, key, id)
	t.layout.db = db
	return t
}

// Where delegates parameterized SQL conditions to GORM and keeps them on the root query.
// Where copies top-level slice arguments without methods. Keep nested values, pointers and custom driver values stable until execution.
func (q Query[M, K, Q]) Where(sql string, args ...any) Q {
	if strings.TrimSpace(sql) == "" {
		return q.wrap(q)
	}
	if condition := groupedCondition(q.layout.db, sql, filterArgs(args)); condition != nil {
		return q.condition(condition, nil)
	}
	return q.wrap(q)
}

// condition keeps invalid filters on the query so failure cannot broaden a write.
func (q Query[M, K, Q]) condition(expr clause.Expression, err error) Q {
	q.Reader = q.Reader.Where(Predicate[M]{owner: q.layout, expr: expr, err: err})
	return q.wrap(q)
}

// WhereIn matches a mapped column against a slice of values. An empty slice matches nothing.
func (q Query[M, K, Q]) WhereIn(column string, values any) Q {
	return q.whereSet(column, values, false)
}

// WhereNotIn excludes a slice of values using SQL NOT IN semantics.
// An empty slice adds no condition and cannot authorize a write on its own.
func (q Query[M, K, Q]) WhereNotIn(column string, values any) Q {
	return q.whereSet(column, values, true)
}

// whereSet snapshots slice elements and handles empty lists before GORM expands them.
func (q Query[M, K, Q]) whereSet(column string, values any, exclude bool) Q {
	if !q.layout.hasColumn(column) {
		return q.condition(nil, fmt.Errorf("orm: unknown filter column %q", column))
	}
	list := reflect.ValueOf(values)
	if values != nil && list.Kind() != reflect.Slice {
		return q.condition(nil, fmt.Errorf("orm: expected a slice for %q, got %T", column, values))
	}
	if values == nil || list.Len() == 0 {
		if exclude {
			return q.wrap(q)
		}
		return q.condition(clause.Expr{SQL: "1 = 0"}, nil)
	}
	items := make([]any, list.Len())
	for i := range items {
		items[i] = list.Index(i).Interface()
	}
	in := clause.IN{Column: clause.Column{Name: column}, Values: items}
	if exclude {
		return q.condition(clause.Not(in), nil)
	}
	return q.condition(in, nil)
}

// WhereID narrows a query to one primary key while keeping existing filters.
func (q Query[M, K, Q]) WhereID(id K) Q {
	q.Reader = q.Reader.Where(q.key.Eq(id))
	return q.wrap(q)
}

// WhereIDs matches any of the supplied primary keys in a single statement.
// An empty slice matches no rows. The database's statement parameter limit applies.
func (q Query[M, K, Q]) WhereIDs(ids []K) Q {
	keys := make([]any, len(ids))
	for i, id := range ids {
		keys[i] = id
	}
	q.Reader = q.Reader.Where(q.key.in(keys))
	return q.wrap(q)
}

// filterArgs snapshots request buffers while leaving custom SQL values in control of their encoding.
func filterArgs(args []any) []any {
	out := slices.Clone(args)
	for i, arg := range out {
		v := reflect.ValueOf(arg)
		if v.Kind() != reflect.Slice || v.Len() == 0 || v.Type().NumMethod() != 0 {
			continue
		}
		owned := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(owned, v)
		out[i] = owned.Interface()
	}
	return out
}

// groupedCondition preserves a filter's SQL boundary when callers combine it with an owner or tenant constraint.
func groupedCondition(db *gorm.DB, sql string, args []any) clause.Expression {
	exprs := db.Statement.BuildCondition(sql, args...)
	if len(exprs) == 0 {
		return nil
	}
	return clause.Expr{SQL: "(?\n)", Vars: []any{clause.And(exprs...)}}
}

// OrderBy sorts root records by a mapped column in ascending order.
func (q Query[M, K, Q]) OrderBy(column string) Q {
	return q.orderBy(column, false)
}

// OrderByDesc sorts root records by a mapped column in descending order.
func (q Query[M, K, Q]) OrderByDesc(column string) Q {
	return q.orderBy(column, true)
}

// orderBy keeps sort precedence in call order and preserves independent branches of a query.
func (q Query[M, K, Q]) orderBy(column string, desc bool) Q {
	q.order = append(slices.Clip(q.order), clause.OrderByColumn{Column: clause.Column{Name: column}, Desc: desc})
	return q.wrap(q)
}

// Limit bounds the root page while preserving the selected relationships.
func (q Query[M, K, Q]) Limit(n int) Q {
	q.Reader = q.Reader.Limit(n)
	return q.wrap(q)
}

// Offset skips root records while retaining the generated model's relationship methods.
func (q Query[M, K, Q]) Offset(n int) Q {
	q.Reader = q.Reader.Offset(n)
	return q.wrap(q)
}

// Changes identifies a generated update projection for M.
type Changes[M any] interface {
	// ORMColumns includes zero and NULL values and skips absent embedded pointer groups.
	ORMColumns(*M) map[string]any
}

// updateMapping pairs an exact type with its optional generated writer.
// Storing the concrete function avoids boxing each edit or matching a promoted method.
type updateMapping struct {
	typ   reflect.Type
	write any
}

// MapUpdate records the exact struct types accepted by the generated model query.
// An unsynced struct embedding another update must not silently write only its embedded fields.
func MapUpdate[T Changes[M], M any, K comparable](t Table[M, K]) {
	t.layout.updates = append(t.layout.updates, updateMapping{typ: reflect.TypeFor[T]()})
}

// MapUpdateInto registers the generated writer for a concrete update struct.
// The writer must produce the same fields as ORMColumns and must not retain the
// destination map. UpdateEach clears and reuses it between records.
func MapUpdateInto[T Changes[M], M any, K comparable](t Table[M, K], write func(T, *M, map[string]any)) {
	t.layout.updates = append(t.layout.updates, updateMapping{typ: reflect.TypeFor[T](), write: write})
}

// Update writes a model projection to rows selected by Where and reports the driver's affected-row count.
func (q Query[M, K, Q]) Update(ctx context.Context, changes Changes[M]) (int64, error) {
	stmt, err := q.filteredWrite(ctx, "update")
	if err != nil {
		return 0, err
	}
	values, err := q.updateValues(changes)
	if err != nil {
		return 0, err
	}
	result := stmt.Updates(values)
	return result.RowsAffected, result.Error
}

// updateValues enforces the same declared projection for shared and per-record updates.
func (q Table[M, K]) updateValues(changes Changes[M]) (map[string]any, error) {
	v := reflect.ValueOf(changes)
	if !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return nil, errors.New("orm: missing update struct")
	}
	typ := reflect.Indirect(v).Type()
	if !slices.ContainsFunc(q.layout.updates, func(mapping updateMapping) bool { return mapping.typ == typ }) {
		return nil, fmt.Errorf("orm: unmapped update %T; run ormgen sync", changes)
	}
	values := changes.ORMColumns(new(M))
	if err := q.validateColumns(values); err != nil {
		return nil, err
	}
	return values, nil
}

// checkWriteOptions prevents a write from silently ignoring part of a read selection.
func (q Reader[M, K]) checkWriteOptions(op string) error {
	if q.hasReadOptions() {
		return fmt.Errorf("orm: %s does not support Limit, Offset, OrderBy or preloads", op)
	}
	return nil
}

// filteredWrite keeps model read scopes from being silently discarded by a bulk write.
func (q Query[M, K, Q]) filteredWrite(ctx context.Context, op string) (*gorm.DB, error) {
	if len(q.predicates) == 0 {
		return nil, fmt.Errorf("orm: %s requires Where", op)
	}
	if err := q.checkWriteOptions(op); err != nil {
		return nil, err
	}
	if op == "restore" {
		db, err := q.layout.source(ctx)
		if err != nil {
			return nil, err
		}
		return filteredTable(ctx, db.Session(&gorm.Session{}).Unscoped(), q.layout, q.predicates)
	}
	return q.rootFilter(ctx)
}

// DeleteWhere removes the matching rows using the deletion policy declared by the model.
func (q Query[M, K, Q]) DeleteWhere(ctx context.Context) (int64, error) {
	stmt, err := q.filteredWrite(ctx, "delete")
	if err != nil {
		return 0, err
	}
	result := q.layout.deleteRows(stmt)
	return result.RowsAffected, result.Error
}

// UpdateColumn writes one mapped non-key column using a value or a bound GORM expression.
func (q Query[M, K, Q]) UpdateColumn(ctx context.Context, column string, value any) (int64, error) {
	stmt, err := q.filteredWrite(ctx, "update")
	if err != nil {
		return 0, err
	}
	values := map[string]any{column: value}
	if err := q.validateColumns(values); err != nil {
		return 0, err
	}
	result := stmt.Updates(values)
	return result.RowsAffected, result.Error
}

// Add atomically adds a signed integer delta to a mapped numeric column.
// A negative delta decrements the value. SQL NULL remains NULL.
func (q Query[M, K, Q]) Add(ctx context.Context, column string, delta int64) (int64, error) {
	if c := q.layout.column(column); c == nil || !c.numeric {
		return 0, fmt.Errorf("orm: expected a numeric column, got %q", column)
	}
	return q.UpdateColumn(ctx, column, gorm.Expr("? + ?", clause.Column{Name: column}, delta))
}

// Save inserts a new record or replaces the mapped scalar fields of an existing record.
// An assigned ID must already exist. Associations are never saved implicitly.
func (q Query[M, K, Q]) Save(ctx context.Context, row *M) error {
	if row == nil {
		return errors.New("orm: nil record")
	}
	id := *q.key.ref(row)
	var zero K
	if q.layout.compound == nil && id == zero {
		return q.Insert(ctx, row)
	}
	values := q.recordValues(row)
	delete(values, q.layout.deleted)
	if len(values) == 0 {
		if _, err := q.keySource(ctx); err != nil {
			return err
		}
		_, err := q.ByID(ctx, id)
		return err
	}
	return q.Table.update(ctx, id, values)
}

// UpdateByID writes dynamic column assignments to a single primary key.
func (q Query[M, K, Q]) UpdateByID(ctx context.Context, id K, values map[string]any) error {
	if err := q.validateColumns(values); err != nil {
		return err
	}
	return q.Table.update(ctx, id, values)
}

// validateColumns prevents empty writes or changes to an unmapped column or primary key.
func (t Table[M, K]) validateColumns(values map[string]any) error {
	if len(values) == 0 {
		return errors.New("orm: update requires a column")
	}
	for name := range values {
		if t.primaryColumn(name) || !t.layout.writable(name) {
			return fmt.Errorf("orm: invalid update column %q", name)
		}
	}
	return nil
}

// Load selects relationships on a model when composing a query.
type Load[M any, K comparable] = Preload[Table[M, K], M]

// Load replaces the selected relationships on existing models without rereading the roots.
// Supply already authorized rows and an unfiltered connection or transaction.
// The slice is updated only after all requested paths succeed.
func (q Query[M, K, Q]) Load(ctx context.Context, rows []M) error {
	db, err := q.layout.source(ctx)
	if err != nil {
		return err
	}
	if db.Error != nil {
		return db.Error
	}
	if len(q.predicates) > 0 || q.hasPage() || len(db.Statement.Clauses) > 0 || len(db.Statement.Joins) > 0 {
		return errors.New("orm: Load requires an unfiltered root; apply conditions to the relationship")
	}
	if err := q.validateIncludes(); err != nil {
		return err
	}
	if len(rows) == 0 || len(q.includes) == 0 {
		return nil
	}
	// Generated loaders replace relationship fields, so a shallow copy isolates failed loads.
	staged := slices.Clone(rows)
	if err := q.loadRelations(ctx, db, staged); err != nil {
		return err
	}
	copy(rows, staged)
	return nil
}

// With merges model selections so common path prefixes share a read.
func (q Query[M, K, Q]) With(paths ...Load[M, K]) Q {
	for _, path := range paths {
		var rel Relation[M]
		if path != nil {
			rel = path(q.Table)
		}
		q.Reader = q.Reader.With(rel)
	}
	return q.wrap(q)
}

// modelSource keeps generated queries and their shared table interchangeable.
type modelSource[M any, K comparable] = interface{ tableHandle() Table[M, K] }

// tableHandle exposes the mapping without opening a second connection.
func (t Table[M, K]) tableHandle() Table[M, K] { return t }

// ManyPath attaches child collections through the given foreign key.
func ManyPath[P, C any, K Key, CK comparable, Q modelSource[C, CK]](field, column string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, []C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Collection(parent, set)
		out.link = relationLink{local: parent.key.name, remote: column}
		bindChildren(out, Column[C, K]{child.layout, column, key})
		return child, out
	}, paths...)
}

// ThroughPath batches a collection through the join model on the root query's connection.
func ThroughPath[P, C, J any, K, CK Key, JK comparable, CQ modelSource[C, CK], JQ modelSource[J, JK]](field string, open func(C, *gorm.DB) CQ, pivot func(J, *gorm.DB) JQ, from, to string, source func(*J) *K, target func(*J) *CK, set func(*P, []C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		var link J
		child := open(record, parent.layout.db).tableHandle()
		join := pivot(link, parent.layout.db).tableHandle()
		out := Collection(parent, set)
		out.link = relationLink{local: parent.key.name, remote: child.key.name, pivot: &pivotLink{table: join.layout.name, from: from, to: to, deleted: join.layout.deleted}}
		through(out, Column[J, K]{join.layout, from, source}, Column[J, CK]{join.layout, to, target}, child.Primary())
		return child, out
	}, paths...)
}

// MorphManyPath batches children by owner ID and restricts the query to the declared owner kind.
func MorphManyPath[P, C any, K Key, CK comparable, Q modelSource[C, CK]](field, column, kindColumn, kind string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, []C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Collection(parent, set)
		filter := Predicate[C]{owner: child.layout, expr: clause.Eq{Column: clause.Column{Name: kindColumn}, Value: kind}}
		out.link = relationLink{local: parent.key.name, remote: column, targetFilter: filter.expr}
		bindMorph(out, filter, Column[C, K]{child.layout, column, key}, func(id K) K { return id })
		return child, out
	}, paths...)
}

// OnePath attaches the unique dependent, if present, through its foreign key.
func OnePath[P, C any, K Key, CK comparable, Q modelSource[C, CK]](field, column string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, *C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Reference(parent, set)
		out.link = relationLink{local: parent.key.name, remote: column}
		bindOne(out, parent.Primary(), Column[C, K]{child.layout, column, key}, false)
		return child, out
	}, paths...)
}

// ParentPath resolves a foreign key on each child to its parent.
func ParentPath[C any, CK comparable, P any, K Key, Q modelSource[P, K]](field, column string, open func(P, *gorm.DB) Q, key func(*C) *K, set func(*C, *P), paths ...Load[P, K]) Load[C, CK] {
	return parentPath[C, CK](field, column, nil, open, key, set, paths...)
}

// MorphKey exposes a polymorphic foreign key only to the matching parent type.
// Generated inverse paths use it before collecting IDs so unrelated owners require no query.
func MorphKey[K Key](id *K, actual, kind string) *K {
	if actual != kind {
		return nil
	}
	return id
}

// InversePath supplies the owner discriminator needed to filter inverse relationships in SQL.
// A plain foreign key has an empty kind column and value.
func InversePath[C any, CK comparable, P any, K Key, Q modelSource[P, K]](field, column, kindColumn, kind string, open func(P, *gorm.DB) Q, key func(*C) *K, set func(*C, *P), paths ...Load[P, K]) Load[C, CK] {
	link := &relationLink{local: column, ownerKindColumn: kindColumn, ownerKind: kind}
	return parentPath[C, CK](field, column, link, open, key, set, paths...)
}

// parentPath preserves the original loader for bindings generated before inverse filters.
func parentPath[C any, CK comparable, P any, K Key, Q modelSource[P, K]](field, column string, link *relationLink, open func(P, *gorm.DB) Q, key func(*C) *K, set func(*C, *P), paths ...Load[P, K]) Load[C, CK] {
	return PreloadField(field, func(child Table[C, CK]) (Table[P, K], NestedRelation[C, P]) {
		var record P
		parent := open(record, child.layout.db).tableHandle()
		out := Reference(child, set)
		if link != nil {
			out.link = *link
			out.link.remote = parent.key.name
		}
		bindOne(out, Column[C, K]{child.layout, column, key}, parent.Primary(), true)
		return parent, out
	}, paths...)
}
