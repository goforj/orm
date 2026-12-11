package orm

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Query carries the root filter and selected paths for a model on a database or transaction.
type Query[M any, K ~int64, Q any] struct {
	Table[M, K]
	wrap func(Query[M, K, Q]) Q
}

// Start binds a model's scalar projection to its generated fluent methods.
func Start[M any, K ~int64, Q any](t Table[M, K], wrap func(Query[M, K, Q]) Q) Q {
	return wrap(Query[M, K, Q]{Table: t, wrap: wrap})
}

// Model binds the primary key and table used by both root queries and association reads.
func Model[M any, K ~int64](db *gorm.DB, name, key string, id func(*M) *K) Table[M, K] {
	t := Define(func(ctx context.Context) (*gorm.DB, error) { return db, ctx.Err() }, name, key, id)
	t.layout.db = db
	return t
}

// Where delegates parameterized SQL conditions to GORM and keeps them on the root query.
func (q Query[M, K, Q]) Where(sql string, args ...any) Q {
	exprs := q.layout.db.Statement.BuildCondition(sql, slices.Clone(args)...)
	if len(exprs) > 0 {
		q.Reader = q.Reader.Where(Predicate[M]{q.layout, clause.And(exprs...)})
	}
	return q.wrap(q)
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
	q.order = append(slices.Clone(q.order), clause.OrderByColumn{Column: clause.Column{Name: column}, Desc: desc})
	return q.wrap(q)
}

// Limit bounds the root page while preserving the selected relationships.
func (q Query[M, K, Q]) Limit(n int) Q {
	q.Reader = q.Reader.Limit(n)
	return q.wrap(q)
}

// Update writes the supplied scalar columns for one primary key, including zero and NULL.
func (q Query[M, K, Q]) Update(ctx context.Context, id K, values map[string]any) error {
	return q.Table.updateColumns(ctx, []K{id}, values)
}

// Update collects the fields chosen by a generated model update until Exec.
type Update[M any, K ~int64] struct {
	table  Table[M, K]
	ids    []K
	values map[string]any
}

// NewUpdate binds a generated update to its target IDs and connection.
func NewUpdate[M any, K ~int64](table Table[M, K], ids ...K) Update[M, K] {
	return Update[M, K]{table: table, ids: slices.Clone(ids), values: make(map[string]any)}
}

// SetColumn records the latest value from a generated field setter.
func (u *Update[M, K]) SetColumn(name string, value any) { u.values[name] = value }

// Exec writes the selected fields in one statement and returns gorm.ErrRecordNotFound if no ID matches.
func (u *Update[M, K]) Exec(ctx context.Context) error {
	return u.table.updateColumns(ctx, u.ids, u.values)
}

// updateColumns validates dynamic and generated writes before executing them on the bound table.
func (t Table[M, K]) updateColumns(ctx context.Context, ids []K, values map[string]any) error {
	if len(ids) == 0 {
		return errors.New("orm: update requires a primary key")
	}
	if len(values) == 0 {
		return errors.New("orm: update requires a column")
	}
	for name := range values {
		if name == t.key.name || !t.layout.hasColumn(name) {
			return fmt.Errorf("orm: invalid update column %q", name)
		}
	}
	return t.update(ctx, ids, values)
}

// Load selects relationships on a model when composing a query.
type Load[M any, K ~int64] = Preload[Table[M, K], M]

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

// tableHandle exposes the target mapping to the relationship loader without opening a second connection.
func (t Table[M, K]) tableHandle() Table[M, K] { return t }

// ManyPath attaches child collections through the given foreign key.
func ManyPath[P, C any, K, CK ~int64, Q interface{ tableHandle() Table[C, CK] }](field, column string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, []C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Collection(parent, set)
		bindChildren(out, Column[C, K]{child.layout, column, key})
		return child, out
	}, paths...)
}

// MorphManyPath batches children by owner ID and restricts the query to the declared owner kind.
func MorphManyPath[P, C any, K, CK ~int64, Q interface{ tableHandle() Table[C, CK] }](field, column, kindColumn, kind string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, []C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Collection(parent, set)
		filter := Predicate[C]{owner: child.layout, expr: clause.Eq{Column: clause.Column{Name: kindColumn}, Value: kind}}
		PolymorphicMany(out, filter, Column[C, K]{child.layout, column, key})
		return child, out
	}, paths...)
}

// OnePath attaches the unique dependent, if present, through its foreign key.
func OnePath[P, C any, K, CK ~int64, Q interface{ tableHandle() Table[C, CK] }](field, column string, open func(C, *gorm.DB) Q, key func(*C) *K, set func(*P, *C), paths ...Load[C, CK]) Load[P, K] {
	return PreloadField(field, func(parent Table[P, K]) (Table[C, CK], NestedRelation[P, C]) {
		var record C
		child := open(record, parent.layout.db).tableHandle()
		out := Reference(parent, set)
		bindDependent(out, parent.Primary(), Column[C, K]{child.layout, column, key})
		return child, out
	}, paths...)
}

// ParentPath resolves a foreign key on each child to its parent.
func ParentPath[C any, CK ~int64, P any, K ~int64, Q interface{ tableHandle() Table[P, K] }](field, column string, open func(P, *gorm.DB) Q, key func(*C) *K, set func(*C, *P), paths ...Load[P, K]) Load[C, CK] {
	return PreloadField(field, func(child Table[C, CK]) (Table[P, K], NestedRelation[C, P]) {
		var record P
		parent := open(record, child.layout.db).tableHandle()
		out := Reference(child, set)
		bindParent(out, Column[C, K]{child.layout, column, key}, parent.Primary())
		return parent, out
	}, paths...)
}
