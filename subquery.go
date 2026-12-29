package orm

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
)

// errSession prevents a membership filter from crossing pools, shards or transactions.
var errSession = errors.New("different subquery session")

// WhereHas requires a child that satisfies every nested path without loading any rows.
func (b Bound[T, K, Q]) WhereHas(path Load[T]) Q { return b.WhereHasAtLeast(path, 1) }

// WhereMissing includes parents with null references or no visible matching child.
func (b Bound[T, K, Q]) WhereMissing(path Load[T]) Q { return b.next(relatedRows(b.Query, path, 0)) }

// WhereHasAtLeast counts matching immediate children, regardless of their descendant counts.
func (b Bound[T, K, Q]) WhereHasAtLeast(path Load[T], minimum int) Q {
	return b.next(matchingRows(b.Query, path, minimum))
}

// matchingRows reserves zero for explicit missing queries.
func matchingRows[T any](q Query[T], path Load[T], minimum int) Query[T] {
	if minimum < 1 {
		q.err = errors.New("relationship minimum must be positive")
		return q
	}
	return relatedRows(q, path, minimum)
}

// WhereHas restricts the children themselves, independently of which descendants are loaded.
func (p Path[P, C]) WhereHas(path Load[C]) Path[P, C] {
	return p.WhereHasAtLeast(path, 1)
}

// WhereHasAtLeast keeps children with the requested number of matching descendants.
func (p Path[P, C]) WhereHasAtLeast(path Load[C], minimum int) Path[P, C] {
	p = p.constrained(path)
	p.child = matchingRows(p.child, path, minimum)
	return p
}

// WhereMissing keeps children that have no visible matching descendant.
func (p Path[P, C]) WhereMissing(path Load[C]) Path[P, C] {
	p = p.constrained(path)
	p.child = relatedRows(p.child, path, 0)
	return p
}

// constrained propagates a descendant's session even when only its existence is queried.
func (p Path[P, C]) constrained(path Load[C]) Path[P, C] {
	p = p.scoped()
	if p.child.db.cfg == nil && !missingInput(path) {
		if db, err := path.loadScope(); err == nil && db != nil {
			p.child.db = *db
		}
	}
	return p
}

// relatedRows keeps an invalid relationship from authorizing an unfiltered write.
func relatedRows[T any](q Query[T], path Load[T], minimum int) Query[T] {
	if q.model == nil || missingInput(path) {
		q.err = errors.New("missing relationship path")
		return q
	}
	return path.filter(q, minimum)
}

// filter applies nested selectors to the same child and keeps the original path reusable.
func (p Path[P, C]) filter(q Query[P], minimum int) Query[P] {
	if err := p.loadError(); err != nil {
		q.err = err
		return q
	}
	child := p.child
	if child.db.cfg != nil && !child.db.sameSession(q.db) {
		q.err = errSession
		return q
	}
	if p.limit >= 0 || child.order != "" || child.model == nil {
		q.err = errors.New("membership requires a relationship without ordering or limits")
		return q
	}

	for _, path := range p.children {
		child = relatedRows(child, path, 1)
	}
	if p.match != nil {
		return p.match(q, child, minimum)
	}
	local := p.ownerColumn(q.model)
	if p.parentKind == "" {
		return matchCount(q, local, child, p.remote, minimum, "")
	}
	if minimum > 0 {
		return matchCount(q.Where(p.parentKind+" = ?", p.kind), local, child, p.remote, minimum, "")
	}
	// A different discriminator is missing even if the ID belongs to both tables.
	other := q.model.Query(q.db).Where(p.parentKind+" IS NULL OR "+p.parentKind+" <> ?", p.kind)
	absent := matchCount(q.model.Query(q.db), local, child, p.remote, 0, "")
	if other.err != nil || absent.err != nil {
		q.err = errors.Join(other.err, absent.err)
		return q
	}
	return addFilter(q, disjunction([][]predicate{predicates(other), predicates(absent)}))
}

// ownerColumn follows a local foreign key for inverses and the owner identity otherwise.
func (p Path[P, C]) ownerColumn(m *Model[P]) string {
	if p.local != "" {
		return p.local
	}
	return m.keys()[0]
}

// OnOwner marks the source column and discriminator of an inverse path.
func (p Path[P, C]) OnOwner(column, kindColumn, kind string) Path[P, C] {
	p = p.scoped()
	p.local = column
	p.parentKind = kindColumn
	p.kind = kind
	return p
}

// WhereSubquery matches a column against a separately scoped single-column subquery.
func WhereSubquery[P, C any](parent querySource[P], local string, child querySource[C], column string) Query[P] {
	q, c := parent.queryHandle(), child.queryHandle()
	// The return type exposes mutations unavailable to an append-only caller.
	if q.appendOnly {
		q.err = ErrScope
		return q
	}
	if !c.db.sameSession(q.db) {
		q.err = errSession
		return q
	}
	return membership(q, local, c, column)
}

// membership threads the outer placeholder offset through all inner predicates.
func membership[P, C any](q Query[P], local string, c Query[C], column string) Query[P] {
	return matchCount(q, local, c, column, 1, "")
}

// matchCount groups only for thresholds above one. A pivot counts distinct target keys.
func matchCount[P, C any](q Query[P], local string, c Query[C], column string, minimum int, distinct string) Query[P] {
	if c.model == nil || !slices.Contains(q.model.Columns, local) || !slices.Contains(c.model.Columns, column) {
		q.err = errColumn
		return q
	}
	if q.model.transformed(local) {
		q.err = errStoredExpression
		return q
	}
	test, err := membershipPredicate(q.model.Columns, local, c, column, minimum, distinct)
	if err != nil {
		q.err = err
		return q
	}
	return addFilter(q, test)
}

// membershipPredicate shares the same scope and shape checks for independent and related queries.
func membershipPredicate[C any](columns []string, local string, c Query[C], column string, minimum int, distinct string) (predicate, error) {
	if c.model.transformed(column) || c.model.transformed(distinct) {
		return predicate{}, errStoredExpression
	}
	if minimum == 0 {
		// A single null in a NOT IN subquery would hide every unmatched parent.
		c = c.Where(column + " IS NOT NULL")
	}
	if c.err != nil {
		return predicate{}, c.err
	}
	if !mappedScalar(local, columns) || !mappedScalar(column, c.model.Columns) || c.limit >= 0 || c.offset != 0 || c.lock || len(c.loads) > 0 || c.order != "" {
		return predicate{}, errors.New("invalid membership subquery")
	}
	test := predicate{compile: func(ctx context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		inner, err := secureQuery(ctx, c, d, false)
		if err != nil {
			return nil, err
		}
		table, err := d.table(inner.model.Name)
		if err != nil {
			return nil, err
		}
		d.writeScalar(b, local)
		if minimum == 0 {
			b.WriteString(" NOT")
		}
		b.WriteString(" IN (SELECT ")
		d.writeScalar(b, column)
		b.WriteString(" FROM " + table)
		args, err = writeWhere(ctx, inner.db, b, predicates(inner), args)
		if err != nil {
			return nil, err
		}
		if minimum > 1 {
			count := "*"
			if distinct != "" {
				name, err := d.quote(distinct)
				if err != nil {
					return nil, err
				}
				count = "DISTINCT " + name
			}
			b.WriteString(" GROUP BY ")
			d.writeScalar(b, column)
			b.WriteString(" HAVING COUNT(" + count + ") >= ")
			d.writeParam(b, len(args)+1)
			args = append(args, minimum)
		}
		b.WriteByte(')')
		return args, nil
	}}
	// Preserve the subquery for policy checks, even when its ID list is explicitly empty.
	if c.predicateScope() == "empty" {
		test.op = "empty"
		if minimum == 0 {
			test.op = "all"
		}
	}
	if minimum == 0 {
		test = disjunction([][]predicate{{{column: local, op: "IS NULL"}}, {test}})
	}
	return test, nil
}

// Joined contains the left and right projections returned by a join.
type Joined[L, R any] struct {
	Left  L
	Right R
}

// Join returns all pairs from two filtered models, applying policy within each derived table.
func Join[L, R any](ctx context.Context, left querySource[L], local string, right querySource[R], foreign string) ([]Joined[L, R], error) {
	return joinModels(ctx, left.queryHandle(), local, right.queryHandle(), foreign)
}

// joinModels binds complete pairs directly with the generated scanners.
func joinModels[L, R any](ctx context.Context, l Query[L], local string, r Query[R], foreign string) ([]Joined[L, R], error) {
	if l.model == nil || r.model == nil || local == "" || foreign == "" {
		return nil, errColumn
	}
	if l.err != nil {
		return nil, l.err
	}
	if r.err != nil {
		return nil, r.err
	}
	return joinRows(ctx, l, local, r, foreign, projection[L]{columns: l.model.Columns, bind: l.model.Bind}, projection[R]{columns: r.model.Columns, bind: r.model.Bind}, false)
}

// JoinAs selects two report structs using the same column rules as ProjectWith.
// Join keys may be omitted from either result. Model callbacks do not run on reports.
func JoinAs[A, B, L, R any](ctx context.Context, left querySource[L], local string, right querySource[R], foreign string) ([]Joined[A, B], error) {
	return joinReports[A, B](ctx, left.queryHandle(), local, right.queryHandle(), foreign, false, reflect.StructField.IsExported)
}

// joinReports validates only the right side of a left join for unmatched rows.
func joinReports[A, B, L, R any](ctx context.Context, l Query[L], local string, r Query[R], foreign string, outer bool, include func(reflect.StructField) bool) ([]Joined[A, B], error) {
	a, err := reportFields[A](l, nil, include)
	if err != nil {
		return nil, err
	}
	b, err := reportFields[B](r, nil, include)
	if err != nil {
		return nil, err
	}
	if outer {
		if err := nullableReport[B](); err != nil {
			return nil, err
		}
	}
	return joinRows(ctx, l, local, r, foreign, a, b, outer)
}

// joinColumns qualifies each field so the join keys remain private to the derived tables.
func (d DB) joinColumns(b *strings.Builder, alias string, columns []string, key string) error {
	if slices.Contains(columns, key) {
		b.WriteString(alias + ".*")
		return nil
	}
	for i, col := range columns {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(alias)
		b.WriteByte('.')
		if err := d.writeIdentifier(b, col); err != nil {
			return err
		}
	}
	return nil
}

// joinRows keeps each side's mandatory predicates inside its own derived table.
func joinRows[A, B, L, R any](ctx context.Context, l Query[L], local string, r Query[R], foreign string, left projection[A], right projection[B], outer bool) ([]Joined[A, B], error) {
	if l.model.transformed(local) || r.model.transformed(foreign) {
		return nil, errStoredExpression
	}
	if !l.db.sameSession(r.db) || !slices.Contains(l.model.Columns, local) || !slices.Contains(r.model.Columns, foreign) {
		return nil, errors.New("invalid join")
	}
	var out []Joined[A, B]
	err := l.db.run(ctx, l.model.Name, "join", false, false, func(ctx context.Context, d DB, e *Event) error {
		var b strings.Builder
		b.WriteString("SELECT ")
		if err := d.joinColumns(&b, "a", left.columns, local); err != nil {
			return err
		}
		b.WriteByte(',')
		if err := d.joinColumns(&b, "b", right.columns, foreign); err != nil {
			return err
		}
		b.WriteString(" FROM (")
		args, err := derived(ctx, d, &b, l, left.columns, local, nil)
		if err != nil {
			return err
		}
		b.WriteString(") AS a ")
		if outer {
			b.WriteString("LEFT ")
		}
		b.WriteString("JOIN (")
		args, err = derived(ctx, d, &b, r, right.columns, foreign, args)
		if err != nil {
			return err
		}
		a, err := d.quote(local)
		if err != nil {
			return err
		}
		c, err := d.quote(foreign)
		if err != nil {
			return err
		}
		b.WriteString(") AS b ON a." + a + "=b." + c)
		rows, err := d.modelRows(ctx, b.String(), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := len(left.columns)
		dest := make([]any, n+len(right.columns))
		var binary binaryColumns
		for rows.Next() {
			out = append(out, Joined[A, B]{})
			v := &out[len(out)-1]
			left.bind(&v.Left, dest[:n])
			right.bind(&v.Right, dest[n:])
			l.model.bindStorage(d.cfg, left.columns, dest[:n])
			r.model.bindStorage(d.cfg, right.columns, dest[n:])
			binary.bind(dest)
			if err := binary.scanMapped(&rows, dest); err != nil {
				return err
			}
			e.Rows++
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// derived rejects windows that would otherwise move across the join boundary.
func derived[T any](ctx context.Context, d DB, b *strings.Builder, q Query[T], selected []string, key string, args []any) ([]any, error) {
	if q.limit >= 0 || q.offset != 0 || q.lock || q.order != "" || len(q.loads) > 0 {
		return nil, errors.New("join needs filtered sources without windows")
	}
	q, err := secureQuery(ctx, q, d, false)
	if err != nil {
		return nil, err
	}
	table, err := d.table(q.model.Name)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(selected, key) {
		selected = append(slices.Clip(selected), key)
	}
	b.WriteString("SELECT ")
	if err := d.writeColumns(b, selected); err != nil {
		return nil, err
	}
	b.WriteString(" FROM " + table)
	return writeWhere(ctx, q.db, b, predicates(q), args)
}

// RelatedAggregate groups a filtered child query by its foreign key, restricting it to visible parents.
// Missing groups have no map entry. A nil value denotes an all-null group.
func RelatedAggregate[V any, K comparable, P, C any](ctx context.Context, parent querySource[P], local string, child querySource[C], foreign, function, column string) (map[K]*V, error) {
	p, c := parent.queryHandle(), child.queryHandle()
	if c.model.transformed(column) || c.model.transformed(foreign) {
		return nil, errStoredExpression
	}
	if !p.db.sameSession(c.db) || !slices.Contains(c.model.Columns, column) || c.offset != 0 || c.limit >= 0 || c.order != "" || c.lock || len(c.loads) > 0 {
		return nil, errors.New("invalid aggregate source")
	}
	function = strings.ToUpper(function)
	switch function {
	case "COUNT", "MIN", "MAX", "SUM", "AVG":
	default:
		return nil, errors.New("unknown aggregate function")
	}
	c = membership(c, foreign, p, local)
	if c.err != nil {
		return nil, c.err
	}
	out := make(map[K]*V)
	err := p.db.run(ctx, p.model.Name, "related", false, false, func(ctx context.Context, d DB, e *Event) error {
		c, err := secureQuery(ctx, c, d, false)
		if err != nil {
			return err
		}
		key, err := d.quote(foreign)
		if err != nil {
			return err
		}
		field, err := d.quote(column)
		if err != nil {
			return err
		}
		text, args, err := selectSQL(ctx, c, d, key+","+function+"("+field+")", true)
		if err != nil {
			return err
		}
		rows, err := d.modelRows(ctx, text+" GROUP BY "+key, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var binary binaryColumns
		for rows.Next() {
			var id K
			var value *V
			dest := []any{&id, &value}
			binary.bind(dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			out[id] = value
			e.Rows++
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
