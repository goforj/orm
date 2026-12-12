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
	bindOne(inv, fk, m.key, true)
}

// bindChildren loads a batch even when only the collection side was requested.
func bindChildren[P, C any, K Key](m *Many[P, C, K], fk Column[C, K]) {
	m.fetch = func(ctx context.Context, db *gorm.DB, parents []P, nested childPlan[C]) error {
		return loadChildren(ctx, db, parents, nested, m, fk, func(id K) K { return id })
	}
}

// loadChildren attaches plain and polymorphic collections through the same batch lookup.
// Store bindings may use different named integer keys on either side.
func loadChildren[P, C any, K, FK Key](ctx context.Context, db *gorm.DB, parents []P, nested childPlan[C], out *Many[P, C, K], foreign Column[C, FK], asForeign func(K) FK, filters ...Predicate[C]) error {
	grouped, err := matches(ctx, db, parents, out.key, foreign, nested, filters...)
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

// bindOne resolves both directions of a single-valued relationship. A non-null
// foreign key requires a parent unless a visibility rule can exclude that row.
func bindOne[S, T any, K Key](out *One[S, T], from Column[S, K], to Column[T, K], required bool) {
	out.fetch = func(ctx context.Context, db *gorm.DB, rows []S, nested childPlan[T]) error {
		if nested.scope.limited() {
			return errors.New("orm: preload Limit requires a collection")
		}
		strict := required && !to.table.filtersTargets(db, nested.scope)
		targets, err := readReferences(ctx, db, relationKeys(rows, from.ref), to, nested, strict)
		if err != nil {
			return err
		}
		for i := range rows {
			id := from.ref(&rows[i])
			if id == nil {
				out.assign(&rows[i], nil)
				continue
			}
			target, found := targets[*id]
			if found && target == nil {
				return fmt.Errorf("orm: expected at most one row matching %s.%s", to.table.name, to.name)
			}
			if !found && strict {
				return fmt.Errorf("orm: required %s.%s parent missing", from.table.name, from.name)
			}
			out.assign(&rows[i], target)
		}
		return nil
	}
}

// readReferences keeps one owned record per key so retaining one parent cannot retain the batch.
func readReferences[T any, K Key](ctx context.Context, db *gorm.DB, keys []any, to Column[T, K], nested childPlan[T], strict bool) (map[K]*T, error) {
	// Only required, visible references have one target for every requested key.
	hint := len(keys)
	if !strict {
		hint = min(hint, keyBatchSize)
	}
	var targets map[K]*T
	add := func(row *T) {
		if targets == nil {
			targets = make(map[K]*T, hint)
		}
		id := *to.ref(row)
		if _, found := targets[id]; found {
			// A nil entry preserves duplicate detection in the caller's original key order.
			targets[id] = nil
		} else {
			record := *row
			targets[id] = &record
		}
	}
	if len(nested.children) == 0 {
		filters := scopePredicates(db, to.table, nested.scope)
		err := forKeyBatches(ctx, db, to, keys, filters, nested.scope, func(query *gorm.DB, _ int) error {
			return to.table.scanEach(query, func(row *T) error {
				add(row)
				return nil
			})
		})
		return targets, err
	}
	rows, err := loadMatches(ctx, db, keys, to, nested)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		add(&rows[i])
	}
	return targets, nil
}

// matches fetches each distinct key once and stays below driver parameter limits.
func matches[S, T any, SK, TK Key](ctx context.Context, db *gorm.DB, rows []S, from Column[S, SK], to Column[T, TK], nested childPlan[T], filters ...Predicate[T]) (map[TK][]T, error) {
	keys := relationKeys(rows, from.ref)
	if len(nested.children) == 0 && len(keys) > 1 {
		return groupBatches(ctx, db, keys, to, nested.scope, filters)
	}
	related, err := loadMatches(ctx, db, keys, to, nested, filters...)
	if err != nil {
		return nil, err
	}
	grouped := make(map[TK][]T, min(len(keys), len(related), keyBatchSize))
	// A single owner can take the complete scan without pinning unrelated rows or spare capacity.
	if len(keys) == 1 && len(related) > 0 && len(related) == cap(related) && sameOwner(related, to) {
		grouped[*to.ref(&related[0])] = related
		return grouped, nil
	}
	groupRows(grouped, related, to, len(keys))
	return grouped, nil
}

// groupBatches reuses the scan buffer after copying each terminal collection into independent storage.
func groupBatches[T any, K Key](ctx context.Context, db *gorm.DB, keys []any, to Column[T, K], scope loadScope, filters []Predicate[T]) (map[K][]T, error) {
	var grouped map[K][]T
	ps := append(filters, scopePredicates(db, to.table, scope)...)
	var scratch []T
	err := forKeyBatches(ctx, db, to, keys, ps, scope, func(query *gorm.DB, owners int) error {
		attach := func(rows []T) {
			if grouped == nil {
				grouped = make(map[K][]T, min(len(rows), owners))
			}
			groupRows(grouped, rows, to, owners)
		}
		var err error
		scratch, err = to.table.scanGroups(query, scratch[:0], attach)
		if err != nil {
			return err
		}
		attach(scratch)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return grouped, nil
}

// sameOwner checks the scanned Go keys because a database collation can equate distinct strings.
func sameOwner[T any, K Key](rows []T, key Column[T, K]) bool {
	id := *key.ref(&rows[0])
	for i := 1; i < len(rows); i++ {
		if *key.ref(&rows[i]) != id {
			return false
		}
	}
	return true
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

// keyBatchSize bounds complex predicates and keeps small lookups inexpensive on SQLite.
const keyBatchSize = 256

// relationKeys skips the deduplication map while scalar keys arrive in ascending order.
// A custom order or repeated foreign key can put earlier values anywhere in the remaining rows.
func relationKeys[M any, K Key](rows []M, ref func(*M) *K) []any {
	var keys []any
	var last K
	var seen map[K]bool
	for i := range rows {
		id := ref(&rows[i])
		if id == nil {
			continue
		}
		if keys == nil {
			keys = make([]any, 0, min(len(rows), keyBatchSize))
		} else if *id == last {
			continue
		} else if seen == nil && *id < last {
			seen = make(map[K]bool, len(keys))
			for _, key := range keys {
				seen[key.(K)] = true
			}
		}
		if seen != nil {
			if seen[*id] {
				continue
			}
			seen[*id] = true
		}
		last = *id
		keys = append(keys, last)
	}
	return keys
}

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

// readKeys collects every batch before nested relationships load their own keys.
func readKeys[M any, K comparable](ctx context.Context, db *gorm.DB, column Column[M, K], keys []any, filters []Predicate[M], scope loadScope) ([]M, error) {
	var rows []M
	err := forKeyBatches(ctx, db, column, keys, filters, scope, func(query *gorm.DB, _ int) error {
		var err error
		rows, err = column.table.scanInto(query, rows)
		return err
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// filterKeyCapacity reserves known set bindings without evaluating custom SQL expressions.
func filterKeyCapacity[M any](budget, width int, filters []Predicate[M]) int {
	for _, filter := range filters {
		expr := filter.expr
		if negated, ok := expr.(clause.NotConditions); ok && len(negated.Exprs) == 1 {
			expr = negated.Exprs[0]
		}
		if set, ok := expr.(clause.IN); ok {
			budget -= len(set.Values)
		} else {
			budget--
		}
	}

	return max(1, budget/width)
}

// forKeyBatches keeps parameter limits, filters and ordering common to all key lookups.
func forKeyBatches[M any, K comparable](ctx context.Context, db *gorm.DB, column Column[M, K], keys []any, filters []Predicate[M], scope loadScope, read func(*gorm.DB, int) error) error {
	if len(keys) == 0 {
		return nil
	}
	ps := make([]Predicate[M], len(filters)+1)
	copy(ps[1:], filters)
	size := max(1, keyBatchSize/len(column.table.tieBreakers(column.name)))
	// A larger IN list saves round trips on servers. Keep composite and ranked predicates bounded.
	if len(keys) > keyBatchSize && column.name != "" && !scope.limited() && (isPostgres(db) || isMySQL(db)) {
		size = 2048
	}
	if len(filters) > 0 {
		// Large WhereIn and WhereIDs sets share the statement's parameter budget with the key batch.
		budget := 32766
		if isPostgres(db) || isMySQL(db) {
			budget = 65535
		}
		size = min(size, filterKeyCapacity(budget, len(column.table.tieBreakers(column.name)), filters))
	}
	for batch := range slices.Chunk(keys, size) {
		ps[0] = column.in(batch)
		var query *gorm.DB
		var err error
		if scope.limited() {
			query, err = limitedQuery(ctx, db, column, ps, scope)
		} else {
			query, err = selectRows(ctx, db, column.table, column.table.defaultOrder(), ps, scope.order)
		}
		if err != nil {
			return err
		}
		if len(batch) > keyBatchSize {
			// Reserve space for numbered placeholders and their bound values.
			query.Statement.SQL.Grow(100 + 6*len(batch))
			query.Statement.Vars = slices.Grow(query.Statement.Vars, len(batch)+len(filters))
		}
		if err := read(query, len(batch)); err != nil {
			return err
		}
	}
	return nil
}

// groupRows preserves SQL order within each owner's collection.
func groupRows[T any, K comparable](groups map[K][]T, rows []T, key Column[T, K], owners int) {
	if len(rows) == 0 {
		return
	}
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
	// Copy adjacent siblings together without retaining other owners' rows.
	start := 0
	id := *key.ref(&rows[0])
	for i := 1; i < len(rows); i++ {
		next := *key.ref(&rows[i])
		if next != id {
			groups[id] = append(groups[id], rows[start:i]...)
			start, id = i, next
		}
	}
	groups[id] = append(groups[id], rows[start:]...)
}

// HasOne pairs an optional dependent row with its required parent. The database owns uniqueness.
func HasOne[P, C any, K Key](out *One[P, C], primary Column[P, K], fk Column[C, K], inverse *One[C, P]) {
	if out.table.store != fk.table.store || out.table != primary.table || inverse.table != fk.table || out.fetch != nil || inverse.fetch != nil {
		panic("orm: conflicting one-to-one declaration")
	}
	bindOne(out, primary, fk, false)
	bindOne(inverse, fk, primary, true)
}

// ManyToMany declares both directions of a many-to-many association using the join model's keys.
func ManyToMany[A, B, J any, AK, BK Key](left *Many[A, B, AK], a Column[J, AK], b Column[J, BK], right *Many[B, A, BK]) {
	if left.table.store != a.table.store || right.table.store != a.table.store || a.table != b.table || left.fetch != nil || right.fetch != nil {
		panic("orm: conflicting join table declaration")
	}
	through(left, a, b, right.key)
	through(right, b, a, left.key)
}

// linkCapacity avoids repeated growth for small collections without sizing every owner for a large result.
const linkCapacity = 8

// readLinks keeps pivot order while retaining only the keys needed for attachment.
func readLinks[A, J any, AK, BK Key](ctx context.Context, db *gorm.DB, parents []A, owner Column[A, AK], from Column[J, AK], to Column[J, BK]) (map[AK][]BK, error) {
	keys := relationKeys(parents, owner.ref)
	groups := make(map[AK][]BK, min(len(keys), keyBatchSize))
	err := forKeyBatches(ctx, db, from, keys, nil, loadScope{}, func(query *gorm.DB, _ int) error {
		return scanLinks(query, groups, from, to, linkCapacity)
	})
	return groups, err
}

// scanLinks decodes the full mapping so custom fields and scan errors behave like ordinary reads.
func scanLinks[J any, AK, BK Key](query *gorm.DB, groups map[AK][]BK, from Column[J, AK], to Column[J, BK], reserve int) error {
	return from.table.scanEach(query, func(row *J) error {
		source, target := from.ref(row), to.ref(row)
		if source == nil || target == nil {
			return fmt.Errorf("orm: null join key in %s", from.table.name)
		}
		owner, id := *source, *target
		group := groups[owner]
		if group == nil {
			group = make([]BK, 0, reserve)
		}
		groups[owner] = append(group, id)
		return nil
	})
}

// through batches both hops and attaches records in join primary-key order.
func through[A, B, J any, AK, BK Key](out *Many[A, B, AK], from Column[J, AK], to Column[J, BK], target Column[B, BK]) {
	out.fetch = func(ctx context.Context, db *gorm.DB, parents []A, nested childPlan[B]) error {
		var links map[AK][]BK
		var err error
		switch {
		case nested.scope.limited():
			links, err = limitedLinks(ctx, db, parents, out, from, to, target, nested.scope)
			// Reapply eligibility on the second read in case a target changed after ranking.
			nested.scope = loadScope{where: nested.scope.where}
		case len(nested.scope.order) > 0:
			return orderedThrough(ctx, db, parents, out, from, to, target, nested)
		default:
			links, err = readLinks(ctx, db, parents, out.key, from, to)
		}
		if err != nil {
			return err
		}
		var keys []any
		seen := make(map[BK]bool)
		// Visit owners in input order so batch boundaries are independent of map iteration.
		for i := range parents {
			group := links[*out.key.ref(&parents[i])]
			keys = appendKeys(keys, seen, group, func(k *BK) *BK { return k })
		}
		related, err := loadMatches(ctx, db, keys, target, nested)
		if err != nil {
			return err
		}
		targets := indexRows(related, target)
		if len(targets) != len(related) {
			return fmt.Errorf("orm: duplicate join target in %s", target.table.name)
		}
		filtered := target.table.filtersTargets(db, nested.scope)
		for i := range parents {
			group := links[*out.key.ref(&parents[i])]
			children := []B{}
			if !filtered {
				children = make([]B, 0, len(group))
			}
			for _, id := range group {
				row := targets[id]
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
		return loadChildren(ctx, db, parents, nested, out, foreign, asForeign, kind)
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
