package orm

import (
	"context"
	"errors"
	"fmt"
	"runtime/trace"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Relation is a model-specific association accepted by With.
type Relation[M any] interface {
	owner() *layout[M]
	scoped(loadScope) Relation[M]
	merge(Relation[M]) (Relation[M], bool)
	load(context.Context, *gorm.DB, []M) error
}

// binding identifies a relationship across different requested preload paths.
type binding[P, C any] struct {
	table *layout[P]
	fetch func(context.Context, *gorm.DB, []P, childPlan[C]) error
	link  relationLink
}

// slot carries the requested children separately from the store's immutable binding.
type slot[P, C any] struct {
	*binding[P, C]
	childPlan[C]
}

// owner identifies a relationship declared on the query's table.
func (r *slot[P, C]) owner() *layout[P] { return r.table }

// With selects related fields on every child in this batch.
func (r *slot[P, C]) With(first Relation[C], more ...Relation[C]) Relation[P] {
	next := *r
	next.children = mergeRelations(next.children, append([]Relation[C]{first}, more...))
	return &next
}

// plan supplies the same binding for both bare and nested requests.
func (r *slot[P, C]) plan() *slot[P, C] { return r }

// merge combines sibling requests for the same edge before the query reads any rows.
func (r *slot[P, C]) merge(other Relation[P]) (Relation[P], bool) {
	child, ok := other.(interface{ plan() *slot[P, C] })
	if !ok || r.binding != child.plan().binding {
		return nil, false
	}
	next := *r
	next.children = mergeRelations(next.children, child.plan().children)
	next.scope = next.scope.merge(child.plan().scope)
	return &next, true
}

// mergeRelations keeps the first request order while sharing repeated path prefixes.
func mergeRelations[M any](existing, more []Relation[M]) []Relation[M] {
	out := slices.Clone(existing)
	for _, r := range more {
		found := false
		for i, prev := range out {
			if prev == nil {
				continue
			}
			if joined, ok := prev.merge(r); ok {
				out[i], found = joined, true
				break
			}
		}
		if !found {
			out = append(out, r)
		}
	}
	return out
}

// RequireMapping catches an omitted model declaration when constructing the store.
func (r *slot[P, C]) RequireMapping(field string) {
	if r.fetch == nil {
		panic("orm: missing relationship declaration for " + field)
	}
}

// load fetches every requested child before exposing any parent records.
func (r *slot[P, C]) load(ctx context.Context, db *gorm.DB, rows []P) error {
	if r.fetch == nil {
		return errors.New("orm: relationship has no model declaration")
	}
	return r.fetch(ctx, db, rows, r.childPlan)
}

// Many names a collection on the parent and retains its primary key type.
type Many[P, C any, K Key] struct {
	slot[P, C]
	key    Column[P, K]
	assign func(*P, []C)
}

// One names the required parent on the child.
type One[C, P any] struct {
	slot[C, P]
	assign func(*C, *P)
}

// Collection declares a destination for a generated slice field.
func Collection[P, C any, K Key](t Table[P, K], set func(*P, []C)) *Many[P, C, K] {
	return &Many[P, C, K]{slot[P, C]{binding: &binding[P, C]{table: t.layout}}, t.key, set}
}

// Reference declares a destination for a generated parent pointer.
func Reference[C, P any, K comparable](t Table[C, K], set func(*C, *P)) *One[C, P] {
	return &One[C, P]{slot[C, P]{binding: &binding[C, P]{table: t.layout}}, set}
}

// Nullable adapts an optional foreign key for relationship loading. SQL NULL has no parent.
func Nullable[M any, K Key](c Column[M, *K]) Column[M, K] {
	return Column[M, K]{table: c.table, name: c.name, ref: func(m *M) *K { return *c.ref(m) }}
}

// HasMany pairs both directions through one typed foreign key during store construction.
func HasMany[P, C any, K Key](m *Many[P, C, K], fk Column[C, K], inv *One[C, P]) {
	if m.table.store != fk.table.store || inv.table != fk.table || inv.fetch != nil || m.fetch != nil {
		panic("orm: conflicting relationship declaration")
	}
	bindChildren(m, fk)
	bindParent(inv, fk, m.key)
}

// bindChildren loads a batch even when only the collection side was requested.
func bindChildren[P, C any, K Key](m *Many[P, C, K], fk Column[C, K]) {
	m.fetch = func(ctx context.Context, db *gorm.DB, parents []P, nested childPlan[C]) error {
		grouped, err := matches(ctx, db, parents, m.key, fk, nested)
		if err != nil {
			return err
		}
		for i := range parents {
			children := grouped[*m.key.ref(&parents[i])]
			if children == nil {
				children = []C{}
			}
			m.assign(&parents[i], children)
		}
		return nil
	}
}

// bindParent shares required inverse semantics between one-to-one and one-to-many.
func bindParent[P, C any, K Key](inv *One[C, P], fk Column[C, K], primary Column[P, K]) {
	inv.fetch = func(ctx context.Context, db *gorm.DB, children []C, nested childPlan[P]) error {
		if nested.scope.limited() {
			return errors.New("orm: preload Limit requires a collection")
		}
		grouped, err := matches(ctx, db, children, fk, primary, nested)
		if err != nil {
			return err
		}
		for i := range children {
			id := fk.ref(&children[i])
			if id == nil {
				inv.assign(&children[i], nil)
				continue
			}
			parents := grouped[*id]
			if len(parents) == 0 && (len(nested.scope.where) > 0 || primary.table.hidesDeleted(db)) {
				inv.assign(&children[i], nil)
				continue
			}
			if len(parents) != 1 {
				return fmt.Errorf("orm: required %s.%s parent missing", fk.table.name, fk.name)
			}
			inv.assign(&children[i], &parents[0])
		}
		return nil
	}
}

// matches fetches each distinct key once and stays below driver parameter limits.
func matches[S, T any, SK, TK Key](ctx context.Context, db *gorm.DB, rows []S, from Column[S, SK], to Column[T, TK], nested childPlan[T], filters ...Predicate[T]) (map[TK][]T, error) {
	keys := distinctKeys(rows, from.ref)
	related, err := loadMatches(ctx, db, keys, to, nested, filters...)
	if err != nil {
		return nil, err
	}
	grouped := make(map[TK][]T, min(len(keys), len(related), keyBatchSize))
	groupRows(grouped, related, to, len(keys))
	return grouped, nil
}

// loadMatches finishes the selected descendants before indexing rows by a primary or foreign key.
func loadMatches[T any, K Key](ctx context.Context, db *gorm.DB, keys []any, to Column[T, K], nested childPlan[T], filters ...Predicate[T]) ([]T, error) {
	related, err := readKeys(ctx, db, to, keys, append(filters, scopePredicates(db, to.table, nested.scope)...), nested.scope)
	if err != nil {
		return nil, err
	}
	if err := nested.load(ctx, db, to.table, related); err != nil {
		return nil, err
	}
	return related, nil
}

// in shares key matching between explicit scopes and batched relationship reads.
func (c Column[M, K]) in(keys []any) Predicate[M] {
	p := Predicate[M]{owner: c.table}
	switch {
	case len(keys) == 0:
		p.expr = clause.Expr{SQL: "1 = 0"}
	case c.name != "" || c.table.compound == nil:
		p.expr = clause.IN{Column: clause.Column{Name: c.name}, Values: keys}
	case len(keys) == 1:
		// A single GORM OrConditions would join the previous tenant predicate with OR.
		p.expr = c.table.compound.predicate(keys[0])
	default:
		parts := make([]clause.Expression, len(keys))
		for i, key := range keys {
			parts[i] = c.table.compound.predicate(key)
		}
		p.expr = clause.Or(parts...)
	}
	return p
}

// keyBatchSize bounds the parameters used by one association lookup.
const keyBatchSize = 256

// distinctKeys collects non-null keys in first-seen order directly into SQL arguments.
func distinctKeys[M any, K comparable](rows []M, ref func(*M) *K) []any {
	return appendKeys(nil, make(map[K]bool), rows, ref)
}

// appendKeys keeps one deduplication set across groups without flattening all join records.
func appendKeys[M any, K comparable](keys []any, seen map[K]bool, rows []M, ref func(*M) *K) []any {
	for i := range rows {
		id := ref(&rows[i])
		if id == nil || seen[*id] {
			continue
		}
		if keys == nil {
			keys = make([]any, 0, min(len(rows), keyBatchSize))
		}
		seen[*id] = true
		keys = append(keys, *id)
	}
	return keys
}

// readKeys splits distinct keys by the number of parameters needed for each identity.
func readKeys[M any, K comparable](ctx context.Context, db *gorm.DB, column Column[M, K], keys []any, filters []Predicate[M], scope loadScope) ([]M, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	ps := make([]Predicate[M], len(filters)+1)
	copy(ps[1:], filters)
	var rows []M
	for batch := range slices.Chunk(keys, max(1, keyBatchSize/len(column.table.tieBreakers(column.name)))) {
		ps[0] = column.in(batch)
		var err error
		if scope.limited() {
			rows, err = readLimited(ctx, db, column, ps, rows, scope)
		} else {
			rows, err = readInto(ctx, db, column.table, column.table.defaultOrder(), ps, rows, scope.order...)
		}
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// groupRows preserves SQL order within each owner's collection.
func groupRows[T any, K comparable](groups map[K][]T, rows []T, key Column[T, K], owners int) {
	// With at least three rows per owner, counting first avoids repeated slice growth and model copies.
	if owners > 0 && len(rows)/owners >= 3 {
		counts := make(map[K]int, min(owners, keyBatchSize))
		for i := range rows {
			counts[*key.ref(&rows[i])]++
		}
		for k, n := range counts {
			groups[k] = slices.Grow(groups[k], n)
		}
	}
	for i := range rows {
		k := *key.ref(&rows[i])
		groups[k] = append(groups[k], rows[i])
	}
}

// HasOne pairs an optional dependent row with its required parent. The database owns uniqueness.
func HasOne[P, C any, K Key](out *One[P, C], primary Column[P, K], fk Column[C, K], inverse *One[C, P]) {
	if out.table.store != fk.table.store || out.table != primary.table || inverse.table != fk.table || out.fetch != nil || inverse.fetch != nil {
		panic("orm: conflicting one-to-one declaration")
	}
	bindDependent(out, primary, fk)
	bindParent(inverse, fk, primary)
}

// bindDependent enforces the optional single child when loading a unique foreign key.
func bindDependent[P, C any, K Key](out *One[P, C], primary Column[P, K], fk Column[C, K]) {
	out.fetch = func(ctx context.Context, db *gorm.DB, parents []P, nested childPlan[C]) error {
		if nested.scope.limited() {
			return errors.New("orm: preload Limit requires a collection")
		}
		grouped, err := matches(ctx, db, parents, primary, fk, nested)
		if err != nil {
			return err
		}
		for i := range parents {
			rows := grouped[*primary.ref(&parents[i])]
			switch len(rows) {
			case 0:
				out.assign(&parents[i], nil)
			case 1:
				out.assign(&parents[i], &rows[0])
			default:
				return fmt.Errorf("orm: expected at most one %s for %s", fk.table.name, fk.name)
			}
		}
		return nil
	}
}

// ManyToMany declares both directions of a many-to-many association using the join model's keys.
func ManyToMany[A, B, J any, AK, BK Key](left *Many[A, B, AK], a Column[J, AK], b Column[J, BK], right *Many[B, A, BK]) {
	if left.table.store != a.table.store || right.table.store != a.table.store || a.table != b.table || left.fetch != nil || right.fetch != nil {
		panic("orm: conflicting join table declaration")
	}
	through(left, a, b, right.key)
	through(right, b, a, left.key)
}

// through batches both hops and attaches records in join primary-key order.
func through[A, B, J any, AK, BK Key](out *Many[A, B, AK], from Column[J, AK], to Column[J, BK], target Column[B, BK]) {
	out.fetch = func(ctx context.Context, db *gorm.DB, parents []A, nested childPlan[B]) error {
		var links map[AK][]J
		var err error
		switch {
		case nested.scope.limited():
			links, err = limitedLinks(ctx, db, parents, out, from, to, target, nested.scope)
			// Reapply eligibility on the second read in case a target changed after ranking.
			nested.scope = loadScope{where: nested.scope.where}
		case len(nested.scope.order) > 0:
			return orderedThrough(ctx, db, parents, out, from, to, target, nested)
		default:
			links, err = matches(ctx, db, parents, out.key, from, childPlan[J]{})
		}
		if err != nil {
			return err
		}
		var keys []any
		seen := make(map[BK]bool)
		// Visit owners in input order so batch boundaries are independent of map iteration.
		for i := range parents {
			group := links[*out.key.ref(&parents[i])]
			keys = appendKeys(keys, seen, group, to.ref)
		}
		related, err := loadMatches(ctx, db, keys, target, nested)
		if err != nil {
			return err
		}
		targets := indexRows(related, target)
		if len(targets) != len(related) {
			return fmt.Errorf("orm: duplicate join target in %s", target.table.name)
		}
		filtered := len(nested.scope.where) > 0 || target.table.hidesDeleted(db)
		for i := range parents {
			group := links[*out.key.ref(&parents[i])]
			children := []B{}
			if !filtered {
				children = make([]B, 0, len(group))
			}
			for j := range group {
				row := targets[*to.ref(&group[j])]
				if row == nil && filtered {
					continue
				}
				if row == nil {
					return fmt.Errorf("orm: missing join target in %s", target.table.name)
				}
				children = append(children, *row)
			}
			out.assign(&parents[i], children)
		}
		return nil
	}
}

// PolymorphicMany loads rows matching both the parent's numeric ID and the model's discriminator.
func PolymorphicMany[P, C any, K, FK ~int64](out *Many[P, C, K], kind Predicate[C], foreign Column[C, FK]) {
	bindMorph(out, kind, foreign, func(id K) FK { return FK(id) })
}

// bindMorph preserves named integer key conversions for store bindings and exact keys for model queries.
func bindMorph[P, C any, K, FK Key](out *Many[P, C, K], kind Predicate[C], foreign Column[C, FK], asForeign func(K) FK) {
	if out.table.store != foreign.table.store || kind.owner != foreign.table || out.fetch != nil {
		panic("orm: conflicting polymorphic declaration")
	}
	out.fetch = func(ctx context.Context, db *gorm.DB, parents []P, nested childPlan[C]) error {
		grouped, err := matches(ctx, db, parents, out.key, foreign, nested, kind)
		if err != nil {
			return err
		}
		for i := range parents {
			rows := grouped[asForeign(*out.key.ref(&parents[i]))]
			if rows == nil {
				rows = []C{}
			}
			out.assign(&parents[i], rows)
		}
		return nil
	}
}

// Related groups matches by their owner's key without attaching query results to the records.
// Each requested key has a slice, including owners with no matches.
func Related[P, C any, K Key](ctx context.Context, parents []P, key Column[P, K], foreign Column[C, K]) (map[K][]C, error) {
	db, err := foreign.table.source(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := matches(ctx, db, parents, key, foreign, childPlan[C]{})
	if err != nil {
		return nil, err
	}
	for i := range parents {
		id := *key.ref(&parents[i])
		if groups[id] == nil {
			groups[id] = []C{}
		}
	}
	return groups, nil
}

// Preload describes a relationship on a generated model query without opening a connection.
type Preload[Q, M any] func(Q) Relation[M]

// NestedRelation can attach child paths to the batch loader for a relationship.
type NestedRelation[P, C any] interface {
	Relation[P]
	With(Relation[C], ...Relation[C]) Relation[P]
}

// preloadPath delays binding so sibling paths share the same child query and column mappings.
type preloadPath[P, C, Q any] struct {
	table    *layout[P]
	field    string
	bind     func() (Q, NestedRelation[P, C])
	children []Preload[Q, C]
	scope    loadScope
}

// PreloadField identifies a generated relationship by its source table and Go field.
func PreloadField[P, C, Child any, Parent interface{ queryLayout() *layout[P] }](field string, bind func(Parent) (Child, NestedRelation[P, C]), children ...Preload[Child, C]) Preload[Parent, P] {
	children = slices.Clone(children)
	return func(q Parent) Relation[P] {
		return preloadPath[P, C, Child]{q.queryLayout(), field, func() (Child, NestedRelation[P, C]) { return bind(q) }, children, loadScope{}}
	}
}

// queryLayout identifies the model binding that owns a generated path.
func (q Reader[M, K]) queryLayout() *layout[M] { return q.layout }

// owner confines this preload to the table on which it was requested.
func (p preloadPath[P, C, Q]) owner() *layout[P] { return p.table }

// merge preserves both sets of child requests when two paths traverse the same field.
func (p preloadPath[P, C, Q]) merge(other Relation[P]) (Relation[P], bool) {
	next, ok := other.(preloadPath[P, C, Q])
	if !ok || p.table != next.table || p.field != next.field {
		return nil, false
	}
	p.children = append(slices.Clone(p.children), next.children...)
	p.scope = p.scope.merge(next.scope)
	return p, true
}

// load binds only the requested branches before delegating to the ordinary relationship loader.
func (p preloadPath[P, C, Q]) load(ctx context.Context, db *gorm.DB, rows []P) error {
	if len(rows) == 0 {
		return nil
	}
	if trace.IsEnabled() {
		region := trace.StartRegion(ctx, "orm.preload "+p.table.name+"."+p.field)
		defer region.End()
	}
	child, edge := p.bind()
	if len(p.children) == 0 {
		return edge.scoped(p.scope).load(ctx, db, rows)
	}
	nested := make([]Relation[C], len(p.children))
	for i, selectChild := range p.children {
		if selectChild == nil {
			return errors.New("orm: nil nested preload")
		}
		nested[i] = selectChild(child)
	}
	return edge.With(nested[0], nested[1:]...).scoped(p.scope).load(ctx, db, rows)
}
