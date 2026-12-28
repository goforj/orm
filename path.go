package orm

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"reflect"
	"slices"
	"strings"
)

// Load allows paths with different child types on a single parent query.
type Load[P any] interface {
	attach(context.Context, DB, *Model[P], []P) error
	filter(Query[P], int) Query[P]
	loadScope() (*DB, error)
	retainPath(Load[P]) Load[P]
	mergeLoad(Load[P]) (Load[P], error)
}

// Path keeps child predicates and per-parent limits independent of the root.
type Path[P, C any] struct{ *pathState[P, C] }

// pathState lets a Load interface hold one pointer even when the path has descendants.
type pathState[P, C any] struct {
	*pathData[P, C]
	children []Load[C]
	limit    int
}

// pathData holds the mapping and scoped options shared by copies of a path.
// Only paths with membership subqueries require a particular session.
type pathData[P, C any] struct {
	origin              *pathData[P, C]
	child               Query[C]
	unchanged           func() bool
	match               func(Query[P], Query[C], int) Query[P]
	parentKind, kind    string
	name, local, remote string
	through             func(context.Context, DB, string, []any) (string, []any, error)
	link                func(context.Context, DB, *Model[P], string, []P, Query[C], int) error
}

// newPath builds a session-free template shared by generated helpers.
func newPath[P, C any](target *Model[C], remote string) Path[P, C] {
	data := &pathData[P, C]{remote: remote, child: target.Query(DB{})}
	data.origin = data
	return Path[P, C]{&pathState[P, C]{pathData: data, limit: -1}}
}

// scoped isolates edits from the generated path and from other callers using it.
func (p Path[P, C]) scoped() Path[P, C] {
	// Keep the two copies together. Simple limits and nested loads still share the original data.
	var scope struct {
		state pathState[P, C]
		data  pathData[P, C]
	}
	if p.pathState != nil {
		scope.state = *p.pathState
		scope.data = *p.pathData
	}
	scope.state.pathData = &scope.data
	return Path[P, C]{&scope.state}
}

// retainPath stores the concrete value even when a caller passes an embedded Load.
// Reject a reassigned *Path before its replacement can widen a load or a write.
func (p Path[P, C]) retainPath(source Load[P]) Load[P] {
	ref, ok := source.(*Path[P, C])
	if !ok {
		return p
	}
	saved := p.scoped()
	saved.unchanged = func() bool { return *ref == p }
	return saved
}

// appendLoads combines shared branches without editing the parent query's load list.
func appendLoads[P any](base, paths []Load[P]) ([]Load[P], error) {
	loads := slices.Grow(slices.Clip(base), len(paths))
next:
	for _, path := range paths {
		path = path.retainPath(path)
		for i, existing := range loads {
			combined, err := existing.mergeLoad(path)
			if err != nil {
				return nil, err
			}
			if combined != nil {
				loads[i] = combined
				continue next
			}
		}
		loads = append(loads, path)
	}
	return loads, nil
}

// sameLoadFilters compares independently built scopes only when two loads share a destination.
// A compiled predicate contains a closure, so compare its SQL and bindings using logical
// table names and numbered parameters. Planning must never invoke routing or policy callbacks.
func sameLoadFilters(a, b []predicate) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	d := DB{cfg: &Config{Dialect: Postgres}}
	var left, right strings.Builder
	x, err := writeFilters(context.Background(), d, &left, a, nil)
	if err != nil {
		return false
	}
	y, err := writeFilters(context.Background(), d, &right, b, nil)
	return err == nil && left.String() == right.String() && reflect.DeepEqual(x, y)
}

// mergeLoad identifies a destination by its original binding. Different fields can target the same table.
func (p Path[P, C]) mergeLoad(other Load[P]) (Load[P], error) {
	next, ok := other.(Path[P, C])
	if !ok || p.origin != next.origin {
		return nil, nil
	}
	if p.limit != next.limit || p.child.order != next.child.order || p.child.appendOnly != next.child.appendOnly ||
		p.pathData != next.pathData && !sameLoadFilters(predicates(p.child), predicates(next.child)) {
		return nil, fmt.Errorf("conflicting loads for %s: set filters, order and limit on one path", p.name)
	}
	p = p.With(next.children...)
	if next.unchanged != nil {
		before, after := p.unchanged, next.unchanged
		p = p.scoped()
		p.unchanged = func() bool { return (before == nil || before()) && after() }
	}
	return p, p.loadError()
}

// Named records the relationship field once so reports can infer destination names.
func (p Path[P, C]) Named(name string) Path[P, C] {
	p = p.scoped()
	p.name = name
	return p
}

// With appends nested relationships without retaining the caller's slice.
func (p Path[P, C]) With(children ...Load[C]) Path[P, C] {
	if len(children) == 0 || p.pathState == nil {
		return p
	}
	db, err := validateLoads(&p.child.db, children)
	if err != nil {
		p = p.scoped()
		p.child.err = err
		return p
	}
	if p.child.db.cfg == nil && db.cfg != nil {
		p = p.scoped()
		p.child.db = *db
	}
	if len(p.children) == 0 && len(children) == 1 {
		// The common single branch needs one owned slot, even when the caller reuses its slice.
		branch := struct {
			state pathState[P, C]
			child [1]Load[C]
		}{state: *p.pathState, child: [1]Load[C]{children[0].retainPath(children[0])}}
		branch.state.children = branch.child[:]
		return Path[P, C]{&branch.state}
	}
	state := *p.pathState
	state.children, err = appendLoads(p.children, children)
	if err != nil {
		p = p.scoped()
		p.child.err = err
		return p
	}
	return Path[P, C]{&state}
}

// loadScope exposes the session requirement before routing pins a pool or opens a transaction.
func (p Path[P, C]) loadScope() (*DB, error) {
	if err := p.loadError(); err != nil {
		return nil, err
	}
	if p.child.db.cfg == nil {
		return nil, nil
	}
	return &p.child.db, nil
}

// loadError catches incomplete paths before even an empty root query executes.
func (p Path[P, C]) loadError() error {
	if p.pathState == nil || p.link == nil {
		return errors.New("uninitialized relationship path")
	}
	if p.unchanged != nil && !p.unchanged() {
		return errors.New("relationship path changed after With")
	}
	if p.child.appendOnly && p.limit > 0 && p.child.order == "" {
		return errors.New("keyless relationship limit requires explicit ordering")
	}
	return p.child.err
}

// WithoutIdentity marks a keyless child so eager loads never infer a key or reload an insert.
func (p Path[P, C]) WithoutIdentity() Path[P, C] {
	p = p.scoped()
	p.child.appendOnly = true
	return p
}

// Where constrains children without filtering the selected parents.
func (p Path[P, C]) Where(s string, a ...any) Path[P, C] {
	p = p.scoped()
	p.child = p.child.Where(s, a...)
	return p
}

// OrderByDesc controls order within each group.
func (p Path[P, C]) OrderByDesc(col string) Path[P, C] {
	p = p.scoped()
	p.child = p.child.OrderByDesc(col)
	return p
}

// Limit caps each collection separately.
func (p Path[P, C]) Limit(n int) Path[P, C] {
	if n < 0 {
		p = p.scoped()
		p.child.err = errors.New("negative path limit")
		return p
	}
	if p.pathState == nil {
		return p
	}
	state := *p.pathState
	state.limit = n
	return Path[P, C]{&state}
}

// attach pins the target query to the parent's resolved session.
func (p Path[P, C]) attach(ctx context.Context, d DB, model *Model[P], parents []P) error {
	if err := p.loadError(); err != nil {
		return err
	}
	child := p.child
	child.db = d
	child.loads = p.children
	return p.link(ctx, d, model, p.local, parents, child, p.limit)
}

// Load checks scoped parent IDs before attaching paths to a projected page.
func (q Query[T]) Load(ctx context.Context, rows []T) error {
	if q.err != nil {
		return q.err
	}
	if q.offset != 0 || q.limit >= 0 || q.lock || q.order != "" || q.filtered() {
		return errors.New("Load requires a plain root")
	}
	if len(rows) == 0 {
		return nil
	}
	d, err := q.db.pin(ctx, q.model.Name, false)
	if err != nil {
		return err
	}
	if err := authorizePage(ctx, q, d, rows); err != nil {
		return err
	}
	pending := slices.Clone(rows)
	for _, load := range q.loads {
		if err := load.attach(ctx, d, q.model, pending); err != nil {
			return err
		}
	}
	copy(rows, pending)
	return nil
}

// Related attaches has-one, has-many and inverse relationships with nullable keys.
func Related[P, C any, K comparable](target *Model[C], column string, local func(*P) *K, remote func(*C) *K, set func(*P, []C), children ...Load[C]) Path[P, C] {
	path := newPath[P](target, column).With(children...)

	// Generated paths share a template, while each load supplies its own
	// parent IDs. Only the SQL shape belongs to the template.
	var plans modelSQL
	path.link = func(ctx context.Context, d DB, model *Model[P], inverse string, parents []P, q Query[C], limit int) error {
		parentKey := local
		if inverse != "" {
			var err error
			parentKey, err = referenceKeys(model, inverse, parents, local)
			if err != nil {
				return err
			}
		}
		compact := inverse != "" && plainReferenceKey[K]()
		for group := range slices.Chunk(parents, referenceBatch) {
			ids := referenceArgs(group, parentKey, compact)
			var rows []C
			var dest []any
			if len(ids) > 0 && limit != 0 {
				q.hint = len(ids) * 2
				// An inverse path usually has one target per key. The slice
				// can still grow for custom mappings with several matches.
				if limit == 1 || inverse != "" {
					q.hint = len(ids)
				}
				var page *readWindow[C]
				if limit > 0 {
					page = &readWindow[C]{partition: rowPartition{column: column, limit: limit}}
				}
				var err error
				children := ownedSet(q, column, ids, false)
				children.plans = &plans
				rows, dest, err = readModelBindings(ctx, &children, page, column)
				if err != nil {
					return err
				}
			}
			childKey, err := scannedReferenceKeys(target, column, rows, remote, dest)
			if err != nil {
				return err
			}
			spans := newChildSpans[K](len(rows), len(group))
			rows = groupRelated(rows, childKey, spans)
			for i := range group {
				var out []C
				if id := parentKey(&group[i]); id != nil {
					if span, ok := spans[*id]; ok {
						out = rows[span.start:span.end:span.end]
					}
				}
				if limit >= 0 && len(out) > limit {
					out = out[:limit:limit]
				}
				set(&group[i], out)
			}
		}
		return nil
	}
	return path
}

// referenceBatch bounds both the membership query and the offsets of the first occurrences.
const referenceBatch = 500

// referenceIndex holds one-based positions in the argument slice. At most
// half the slots can fill in one batch. No owner or target survives the load.
type referenceIndex struct {
	offsets [referenceBatch * 2]uint16
	seed    maphash.Seed
}

// slot checks the complete key before treating a hash collision as a match.
// Generated integer IDs usually fit directly, even when a page is shuffled.
func (idx *referenceIndex) slot[K comparable](ids []any, key K) *uint16 {
	if n, ok := any(key).(int64); ok {
		pos := &idx.offsets[uint64(n)%uint64(len(idx.offsets))]
		if *pos == 0 || ids[*pos-1].(K) == key {
			return pos
		}
	}
	slot := maphash.Comparable(idx.seed, key) % uint64(len(idx.offsets))
	for idx.offsets[slot] != 0 && ids[idx.offsets[slot]-1].(K) != key {
		slot = (slot + 1) % uint64(len(idx.offsets))
	}
	return &idx.offsets[slot]
}

// referenceArgs preserves every binding for custom encoders. Plain inverse
// references often share a single target, so wait for a second target before
// allocating a full argument list or building an index.
func referenceArgs[P any, K comparable](group []P, key func(*P) *K, compact bool) []any {
	if !compact {
		ids := make([]any, 0, len(group))
		for i := range group {
			if id := key(&group[i]); id != nil {
				ids = append(ids, *id)
			}
		}
		return ids
	}
	var first any
	for i := range group {
		id := key(&group[i])
		if id == nil {
			continue
		}
		if first == nil {
			first = *id
			continue
		}
		if first.(K) != *id {
			return mixedReferenceArgs(group[i+1:], key, first, *id)
		}
	}
	if first == nil {
		return nil
	}
	return []any{first}
}

// mixedReferenceArgs indexes only keys after the first, retaining the first
// occurrence of each key and calling the application accessor once per row.
func mixedReferenceArgs[P any, K comparable](rest []P, key func(*P) *K, first any, second K) []any {
	ids := make([]any, 2, len(rest)+2)
	ids[0], ids[1] = first, second
	index := referenceIndex{seed: maphash.MakeSeed()}
	*index.slot(ids, second) = 2
	for i := range rest {
		id := key(&rest[i])
		if id == nil || *id == first.(K) || *id == ids[len(ids)-1].(K) {
			continue
		}
		slot := index.slot(ids, *id)
		if *slot == 0 {
			ids = append(ids, *id)
			*slot = uint16(len(ids))
		}
	}
	return ids
}

type childSpan struct{ start, end int }

// newChildSpans leaves empty loads without a map, while still letting callers clear stale children.
func newChildSpans[K comparable](rows, parents int) map[K]childSpan {
	if rows == 0 {
		return nil
	}
	return make(map[K]childSpan, min(rows, parents))
}

// groupRelated reuses adjacent child rows and packs interleaved rows in their original order.
// A full slice expression at attachment keeps appends from overwriting another parent's rows.
func groupRelated[C any, K comparable](rows []C, remote func(*C) *K, spans map[K]childSpan) []C {
	if len(rows) == 0 {
		return nil
	}
	_, pack := any((*C)(nil)).(AfterFinder)
	// Adjacent children share one map update, which matters for high-fanout graphs.
	var previous K
	var current childSpan
	active := false
	for i := range rows {
		id := remote(&rows[i])
		if id == nil {
			if active {
				spans[previous] = current
				active = false
			}
			continue
		}
		if active && *id == previous {
			current.end++
			continue
		}
		if active {
			spans[previous] = current
		}
		span, ok := spans[*id]
		if !ok {
			span = childSpan{i, i}
		} else if span.end != i {
			pack = true
		}
		span.end++
		previous, current, active = *id, span, true
	}
	if active {
		spans[previous] = current
	}
	if !pack && cap(rows) <= 2*len(rows) {
		return rows
	}
	// Reserve a disjoint range per key. Never expose spare capacity or hook-owned rows.
	size := 0
	for key, span := range spans {
		spans[key] = childSpan{size, size}
		size += span.end - span.start
	}
	packed := make([]C, size)
	for i := range rows {
		if id := remote(&rows[i]); id != nil {
			span := spans[*id]
			packed[span.end] = rows[i]
			span.end++
			spans[*id] = span
		}
	}
	return packed
}

// Through reads association keys once per group before loading shared targets.
func Through[P, J, C any, A, B comparable](join *Model[J], target *Model[C], left, joinRight, right string, parent func(*P) A, source func(*J) A, dest func(*J) B, key func(*C) B, set func(*P, []C), children ...Load[C]) Path[P, C] {
	p := newPath[P](target, right).With(children...)
	p.through = func(ctx context.Context, d DB, owner string, args []any) (string, []any, error) {
		if !slices.Contains(join.Columns, joinRight) {
			return "", nil, errors.New("unknown pivot key")
		}
		col, err := d.quote(joinRight)
		if err != nil {
			return "", nil, err
		}
		return correlated(ctx, d, join.Query(d), col, left, "="+owner, args)
	}
	p.match = func(q Query[P], c Query[C], minimum int) Query[P] {
		links := membership(join.Query(q.db), joinRight, c, right)
		return matchCount(q, q.model.keys()[0], links, left, minimum, joinRight)
	}
	// A unique link pair lets the membership subquery preserve multiplicity.
	// Keep the two reads when callbacks can inspect or modify individual rows.
	_, joinHook := any((*J)(nil)).(AfterFinder)
	_, targetHook := any((*C)(nil)).(AfterFinder)
	unique := len(join.Keys) == 2 && left != joinRight && slices.Contains(join.Keys, left) && slices.Contains(join.Keys, joinRight)
	p.link = func(ctx context.Context, d DB, _ *Model[P], _ string, parents []P, q Query[C], limit int) error {
		hooks := d.cfg.Hooks
		direct := unique && !joinHook && !targetHook && hooks.Before == nil && hooks.After == nil
		if direct && limit == 0 {
			for i := range parents {
				set(&parents[i], nil)
			}
			return nil
		}
		if len(parents) == 1 && direct {
			linked := join.Query(d).Where(left+" = ?", parent(&parents[0]))
			if limit > 0 {
				q = stableOrder(q).Limit(limit)
			}
			rows, err := membership(q, right, linked, joinRight).All(ctx)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				rows = nil
			}
			set(&parents[0], rows)
			return nil
		}
		readOwner := linkKey(join, left, source)
		readTarget := linkKey(join, joinRight, dest)
		for group := range slices.Chunk(parents, 500) {
			ids := make([]any, len(group))
			for i := range group {
				ids[i] = parent(&group[i])
			}
			linked := ownedSet(join.Query(d), left, ids, false)
			var owners ownerIndex[A, B]
			var counts map[A]int
			var rows []C
			var err error
			targets := q
			if limit > 0 {
				targets = stableOrder(q)
			}
			targets = membership(targets, right, linked, joinRight)
			if direct && limit > 0 {
				owners.streamed = make(map[B][]A)
				rows, err = limitedTargets(ctx, linked, targets, owners.streamed, limit, readOwner, readTarget, key)
			} else {
				links, linkErr := readModels(ctx, linked, nil, left, joinRight)
				if linkErr != nil {
					return linkErr
				}
				owners, counts, err = indexLinks(links, readOwner, readTarget)
				if err != nil {
					return err
				}
				if len(links) > 0 && limit != 0 {
					targets.hint = min(len(owners.last), 1000)
					rows, err = readModels(ctx, targets, nil, right)
				}
			}
			if err != nil {
				return err
			}
			matches := make(map[A][]C, len(group))
			for i := range rows {
				for id := range owners.forKey(key(&rows[i])) {
					list := matches[id]
					if list == nil && counts[id] > 1 {
						// A scoped target query can return fewer rows than the pivot suggests.
						n := min(counts[id], len(rows), 1000)
						if limit > 0 {
							n = min(n, limit)
						}
						list = make([]C, 0, n)
					}
					if limit < 0 || len(list) < limit {
						matches[id] = append(list, rows[i])
					}
				}
			}
			for i := range group {
				set(&group[i], matches[parent(&group[i])])
			}
		}
		return nil
	}
	return p
}

// ownerIndex stores known-size pivots in one allocation and retains per-target
// slices for streaming reads, where growing a node slice can cost more memory.
type ownerIndex[A, B comparable] struct {
	last     map[B]int
	links    []ownerEntry[A]
	streamed map[B][]A
}

// ownerEntry uses a one-based link so zero identifies an absent target.
type ownerEntry[A comparable] struct {
	id   A
	next int
}

// add keeps the last link pointing to the first so iteration follows pivot order.
func (o *ownerIndex[A, B]) add(target B, owner A) {
	index := len(o.links) + 1
	next := index
	if last := o.last[target]; last != 0 {
		next = o.links[last-1].next
		o.links[last-1].next = index
	}
	o.links = append(o.links, ownerEntry[A]{id: owner, next: next})
	o.last[target] = index
}

// forKey visits each owner once per membership, including duplicate pairs.
func (o *ownerIndex[A, B]) forKey(target B) func(func(A) bool) {
	return func(yield func(A) bool) {
		if o.streamed != nil {
			for _, owner := range o.streamed[target] {
				if !yield(owner) {
					return
				}
			}
			return
		}
		last := o.last[target]
		for i := last; i != 0; {
			i = o.links[i-1].next
			if !yield(o.links[i-1].id) || i == last {
				break
			}
		}
	}
}

// indexLinks decodes pivot keys only after the complete link query succeeds.
func indexLinks[J any, A, B comparable](links []J, source func(*J) (A, error), dest func(*J) (B, error)) (ownerIndex[A, B], map[A]int, error) {
	owners := ownerIndex[A, B]{last: make(map[B]int, min(len(links), 1000)), links: make([]ownerEntry[A], 0, len(links))}
	counts := make(map[A]int)
	for i := range links {
		k, err := dest(&links[i])
		if err != nil {
			return ownerIndex[A, B]{}, nil, err
		}
		owner, err := source(&links[i])
		if err != nil {
			return ownerIndex[A, B]{}, nil, err
		}
		counts[owner]++
		owners.add(k, owner)
	}
	return owners, counts, nil
}

// limitedTargets retains each visible target once, even when several owners need it.
// Scanning stops only when every linked owner has a full page. A hidden target can
// leave its owner under the limit, in which case the cursor runs to exhaustion.
func limitedTargets[J, C any, A, B comparable](ctx context.Context, linked Query[J], q Query[C], owners map[B][]A, limit int, source func(*J) (A, error), dest func(*J) (B, error), key func(*C) B) ([]C, error) {
	remaining := make(map[A]int)
	err := eachRow(ctx, linked, new(J), func(link *J) (bool, error) {
		id, err := dest(link)
		if err != nil {
			return false, err
		}
		owner, err := source(link)
		if err != nil {
			return false, err
		}
		owners[id] = append(owners[id], owner)
		remaining[owner] = limit
		return true, nil
	}, nil)
	if err != nil || len(owners) == 0 {
		return nil, err
	}
	var selected []C
	err = eachRow(ctx, q, nil, func(row *C) (bool, error) {
		keep := false
		for _, owner := range owners[key(row)] {
			if n := remaining[owner]; n > 0 {
				keep = true
				if n == 1 {
					delete(remaining, owner)
				} else {
					remaining[owner] = n - 1
				}
			}
		}
		if keep {
			selected = append(selected, *row)
		}
		return len(remaining) > 0, nil
	}, &selected)
	return selected, err
}
