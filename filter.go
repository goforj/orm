package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type predicate struct {
	column, op string
	args       []any
	compile    func(context.Context, DB, *strings.Builder, []any) ([]any, error)
}

const (
	equalTrue  = "= TRUE"
	equalFalse = "= FALSE"
)

// filterOperator avoids resolving TRUE and FALSE as column names on SQLite.
// PostgreSQL needs Boolean literals. MySQL stores Boolean fields as integers.
func (d DB) filterOperator(op string) string {
	if d.cfg.Dialect != Postgres {
		switch op {
		case equalTrue:
			return "= 1"
		case equalFalse:
			return "= 0"
		}
	}
	return op
}

// Where accepts mapped comparisons. Pass decoded model values as in Filter.
// Pass a plain driver value (for example, a string) for an already encoded argument.
// Disjunctions are grouped before adding mandatory filters.
func (q Query[T]) Where(expr string, args ...any) Query[T] {
	if q.model == nil {
		q.err = errors.New("missing query model")
		return q
	}
	if strings.Contains(expr, " OR ") {
		return whereDisjunction(q, expr, args)
	}
	col, op, _ := strings.Cut(expr, " ")
	if q.model.transformed(col) && op != "IS NULL" && op != "IS NOT NULL" {
		q.err = errStoredExpression
		return q
	}
	valid := false
	switch op {
	case "IS NULL", "IS NOT NULL":
		valid = len(args) == 0
	case "= ?", "<> ?", "< ?", "> ?", "<= ?", ">= ?", "LIKE ?":
		valid = len(args) == 1
	case "BETWEEN ? AND ?":
		valid = len(args) == 2
	case "IN ?", "NOT IN ?":
		if len(args) == 1 {
			v := reflect.ValueOf(args[0])
			if v.IsValid() && (v.Kind() == reflect.Slice || v.Kind() == reflect.Array) && v.Type().Elem().Kind() != reflect.Uint8 {
				return filterSet(q, col, args[0], op == "NOT IN ?")
			}
		}
		valid = len(args) > 0
	}
	if !valid || !slices.Contains(q.model.Columns, col) {
		q.err = fmt.Errorf("unsupported predicate %q", expr)
		return q
	}
	if len(args) == 1 {
		valueFilter(&q, col, op, args[0])
		return q
	}
	return addFilter(q, predicate{column: col, op: op, args: predicateArgs(slices.Clone(args))})
}

// cloneArgs keeps caller-owned argument lists independent from the query.
func cloneArgs(args []any) []any {
	return captureArgs(slices.Clone(args))
}

// captureArgs snapshots stored arguments without changing their type.
func captureArgs(out []any) []any {
	for i, v := range out {
		out[i] = typedArgument(v)
	}
	return out
}

// predicateArgs restores pointer-only codecs and snapshots their operands
// before database/sql invokes the encoder, just like a typed comparison.
func predicateArgs(out []any) []any {
	for i, v := range out {
		out[i] = predicateArgument(v)
	}
	return out
}

// predicateArgument can pass exact built-in scalars through without inspecting codecs or copying mutable storage.
func predicateArgument(value any) any {
	if plainArgument(value) {
		return value
	}
	return typedArgument(scannedArgument(value))
}

// ownBuffer preserves named byte slices and their driver.Valuer methods.
func ownBuffer(v any) any {
	if b, ok := v.([]byte); ok {
		return slices.Clone(b)
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8 && !rv.IsNil() {
		snapshot := reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
		reflect.Copy(snapshot, rv)
		return snapshot.Interface()
	}
	return v
}

// filterBlock shares immutable prefixes across branches of a long query.
type filterBlock struct {
	previous *filterBlock
	terms    []predicate
	total    int
	// first shares an allocation with the prefix when appending one condition.
	first [1]predicate
}

// equalityFilter keeps the common prepared comparison in the query until a
// second condition or a new SQL shape needs the full list of predicates.
type equalityFilter struct {
	column string
	value  any
	args   *[1]any
}

// present distinguishes a bound nil operand from an absent filter.
func (f *equalityFilter) present() bool { return f.column != "" }

// term gives branches and SQL inspection their own storage when a scalar has
// neither a captured condition argument nor an execution buffer.
func (f equalityFilter) term() predicate {
	if f.args == nil {
		f.args = &[1]any{f.value}
	}
	return predicate{column: f.column, op: "= ?", args: f.args[:]}
}

// filtered also covers the compact form used before a query branches.
func (q *Query[T]) filtered() bool {
	return q.single.present() || len(q.filters) > 0
}

// firstFilter returns the only term on a plan hit or the first term of a new branch.
func (q *Query[T]) firstFilter() predicate {
	if q.single.present() {
		return q.single.term()
	}
	return q.filters[0]
}

// reserveFilters bounds copying on incremental queries. The caller must add
// at least one term so an empty tail always means an unfiltered query.
func reserveFilters[T any](q *Query[T], n int) {
	if q.single.present() {
		q.filters = make([]predicate, 1, n+1)
		q.filters[0] = q.single.term()
		q.single = equalityFilter{}
		return
	}
	if len(q.filters) >= 4 || q.prefix != nil && len(q.filters) > 0 {
		total := len(q.filters)
		if q.prefix != nil {
			total += q.prefix.total
		}
		q.prefix = &filterBlock{previous: q.prefix, terms: q.filters, total: total}
		q.filters = nil
		if n == 1 {
			q.filters = q.prefix.first[:0]
			return
		}
	}
	tail := make([]predicate, len(q.filters), len(q.filters)+n)
	copy(tail, q.filters)
	q.filters = tail
}

// predicates flattens shared blocks once in binding order at the SQL boundary.
func predicates[T any](q Query[T]) []predicate {
	if q.single.present() {
		return []predicate{q.single.term()}
	}
	if q.prefix == nil {
		return q.filters
	}
	result := make([]predicate, q.prefix.total+len(q.filters))
	copy(result[q.prefix.total:], q.filters)
	for block := q.prefix; block != nil; block = block.previous {
		copy(result[block.total-len(block.terms):], block.terms)
	}
	return result
}

// valueFilter shares an operand allocation with up to two captured predicates.
// Callers pass their local query copy so fluent branches remain independent.
func valueFilter[T any](q *Query[T], column, op string, value any) {
	if (q.single.present() || len(q.filters) == 1) && q.prefix == nil && !q.model.transformed(column) {
		type pair struct {
			term [2]predicate
			arg  [1]any
		}
		var next *pair
		if q.single.present() && q.single.args == nil {
			// Only an inline scalar needs storage for both operands.
			both := new(struct {
				pair
				first [1]any
			})
			both.first[0] = q.single.value
			next = &both.pair
			next.term[0] = predicate{column: q.single.column, op: "= ?", args: both.first[:]}
		} else {
			next = new(pair)
			next.term[0] = q.firstFilter()
		}
		q.single = equalityFilter{}
		next.arg[0] = predicateArgument(value)
		next.term[1] = predicate{column: column, op: op, args: next.arg[:]}
		q.filters = next.term[:]
		return
	}
	if q.filtered() || q.prefix != nil || q.model.transformed(column) {
		*q = addFilter(*q, predicate{column: column, op: op, args: predicateArgs([]any{value})})
		return
	}
	if q.plans != nil && column != "" && op == "= ?" {
		q.single = equalityFilter{column: column, value: predicateArgument(value)}
		return
	}
	var first struct {
		term [1]predicate
		arg  [1]any
	}
	first.arg[0] = value
	first.term[0] = predicate{column: column, op: op, args: predicateArgs(first.arg[:])}
	q.filters = first.term[:]
}

// addFilter keeps sibling queries independent even when a parent has spare capacity.
func addFilter[T any](q Query[T], p predicate) Query[T] {
	if q.model.transformed(p.column) && p.op != "IS NULL" && p.op != "IS NOT NULL" {
		q.err = errStoredExpression
		return q
	}
	reserveFilters(&q, 1)
	q.filters = append(q.filters, p)
	return q
}

// filterSet distinguishes the empty inclusion set from a dangerous empty exclusion.
func filterSet[T any](q Query[T], column string, values any, exclude bool) Query[T] {
	v := reflect.ValueOf(values)
	if !v.IsValid() || v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		q.err = errors.New("expected a mapped column and slice")
		return q
	}
	args := make([]any, v.Len())
	for i := range args {
		args[i] = v.Index(i).Interface()
	}
	return ownedSet(q, column, args, exclude)
}

// ownedSet avoids copying argument lists assembled in the loader or boxed by set.
func ownedSet[T any](q Query[T], column string, args []any, exclude bool) Query[T] {
	if !slices.Contains(q.model.Columns, column) {
		q.err = errors.New("expected a mapped column and slice")
		return q
	}
	if len(args) == 0 {
		if exclude {
			return q
		}
		return addFilter(q, predicate{op: "empty"})
	}
	op := "IN ?"
	if exclude {
		op = "NOT IN ?"
	}
	return addFilter(q, predicate{column: column, op: op, args: predicateArgs(args)})
}

// WhereIn accepts typed slices without forcing callers to box each element.
// Use Filter with a column's In method for typed values.
func (b Bound[T, K, Q]) WhereIn(column string, values any) Q {
	return b.next(filterSet(b.Query, column, values, false))
}

// WhereNotIn treats an empty exclusion as no additional condition.
// Use Filter with a column's NotIn method for typed values.
func (b Bound[T, K, Q]) WhereNotIn(column string, values any) Q {
	return b.next(filterSet(b.Query, column, values, true))
}

// WhereIDs binds each complete identity once, preserving compound key correspondence.
func (b Bound[T, K, Q]) WhereIDs(ids []K) Q {
	if len(ids) == 0 {
		return b.next(addFilter(b.Query, predicate{op: "empty"}))
	}
	keys := b.model.keys()
	if len(ids) > b.db.budget()/len(keys) {
		b.err = errors.New("query exceeds dialect parameter budget")
		return b.next(b.Query)
	}
	if len(keys) == 1 {
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		return b.next(ownedSet(b.Query, keys[0], args, false))
	}
	if b.parts == nil {
		b.err = errors.New("incomplete key")
		return b.next(b.Query)
	}
	for _, key := range keys {
		if !slices.Contains(b.model.Columns, key) {
			b.err = errors.New("unknown key column")
			return b.next(b.Query)
		}
	}
	values := make([]any, 0, len(keys)*len(ids))
	for _, id := range ids {
		parts := b.parts(id)
		if len(parts) != len(keys) {
			b.err = errors.New("incomplete key")
			return b.next(b.Query)
		}
		values = append(values, parts...)
	}
	return b.next(addFilter(b.Query, keyTuples(keys, predicateArgs(values))))
}

// keyTuples avoids rebuilding a query per identity and keeps SQL expression depth constant.
func keyTuples(keys []string, values []any) predicate {
	return predicate{compile: func(_ context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		if len(args)+len(values) > d.budget() {
			return nil, errors.New("query exceeds dialect parameter budget")
		}
		b.WriteByte('(')
		if err := d.writeColumns(b, keys); err != nil {
			return nil, err
		}
		b.WriteString(") IN (")
		if d.cfg.Dialect == SQLite {
			b.WriteString("VALUES ")
		}
		b.Grow(len(values) * 5)
		for i := 0; i < len(values); i += len(keys) {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('(')
			for j := range keys {
				if j > 0 {
					b.WriteByte(',')
				}
				d.writeParam(b, len(args)+i+j+1)
			}
			b.WriteByte(')')
		}
		b.WriteByte(')')
		if len(args) == 0 {
			return slices.Clip(values), nil
		}
		return append(args, values...), nil
	}}
}

// disjunction groups alternatives before mandatory scope predicates are appended.
func disjunction(groups [][]predicate) predicate {
	return groupPredicate(groups, false)
}

// filterScope tracks only guarantees from explicit empty sets. A database lookup
// that happens to find no rows is still a real filter.
func filterScope(filters []predicate) string {
	scope := "all"
	for i := range filters {
		switch filters[i].op {
		case "empty":
			return "empty"
		case "all":
		default:
			scope = ""
		}
	}
	return scope
}

// predicateScope checks shared AND blocks without building a second copy of the SQL bindings.
func (q *Query[T]) predicateScope() string {
	if q.single.present() {
		return ""
	}
	scope := filterScope(q.filters)
	for block := q.prefix; block != nil && scope != "empty"; block = block.previous {
		if prior := filterScope(block.terms); prior != "all" {
			scope = prior
		}
	}
	return scope
}

// groupScope combines AND branches under OR before applying an optional NOT.
func groupScope(groups [][]predicate, negate bool) string {
	scope := "empty"
	for _, group := range groups {
		switch filterScope(group) {
		case "all":
			if negate {
				return "empty"
			}
			return "all"
		case "":
			scope = ""
		}
	}
	if negate && scope == "empty" {
		return "all"
	}
	return scope
}

// groupPredicate preserves argument order when a nested branch contains subqueries.
func groupPredicate(groups [][]predicate, negate bool) predicate {
	return predicate{op: groupScope(groups, negate), compile: func(ctx context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		if negate {
			b.WriteString("NOT ")
		}
		b.WriteByte('(')
		for j, group := range groups {
			if j > 0 {
				b.WriteString(" OR ")
			}
			var err error
			args, err = writeFilters(ctx, d, b, group, args)
			if err != nil {
				return nil, err
			}
		}
		b.WriteByte(')')
		return args, nil
	}}
}

// writeParam appends numbered parameters without allocating an intermediate string per ID.
func (d DB) writeParam(b *strings.Builder, i int) {
	if d.cfg.Dialect != Postgres {
		b.WriteByte('?')
		return
	}
	var digits [20]byte
	b.WriteByte('$')
	b.Write(strconv.AppendInt(digits[:0], int64(i), 10))
}

// writeWhere numbers placeholders after preceding assignments or subqueries.
func writeWhere(ctx context.Context, d DB, b *strings.Builder, filters []predicate, args []any) ([]any, error) {
	if len(filters) == 0 {
		return args, nil
	}
	b.WriteString(" WHERE ")
	return writeFilters(ctx, d, b, filters, args)
}

// filterArgCount counts known bindings so a write can reserve space for all IDs in an IN list.
func filterArgCount(filters []predicate) int {
	n := 0
	for i := range filters {
		n += len(filters[i].args)
	}
	return n
}

// filterBindings sizes private write buffers without flattening shared predicates.
func (q *Query[T]) filterBindings() int {
	if q.single.present() {
		return 1
	}
	n := filterArgCount(q.filters)
	for block := q.prefix; block != nil; block = block.previous {
		n += filterArgCount(block.terms)
	}
	return n
}

// writeFilters compiles an OR of AND groups with explicit parentheses.
func writeFilters(ctx context.Context, d DB, b *strings.Builder, filters []predicate, args []any) ([]any, error) {
	if len(filters) > 1 {
		args = slices.Grow(args, filterArgCount(filters))
	}
	for i, p := range filters {
		if i > 0 {
			b.WriteString(" AND ")
		}
		if p.op == "empty" && p.compile == nil {
			b.WriteString("1=0")
			continue
		}
		if p.compile != nil {
			var err error
			args, err = p.compile(ctx, d, b, args)
			if err != nil {
				return nil, err
			}
			continue
		}
		if err := d.writeIdentifier(b, p.column); err != nil {
			return nil, err
		}
		b.WriteByte(' ')
		op, _, _ := strings.Cut(p.op, "?")
		b.WriteString(d.filterOperator(op))
		list := p.op == "IN ?" || p.op == "NOT IN ?"
		if list {
			b.Grow(len(p.args) * 4)
			b.WriteByte('(')
		}
		start := len(args)
		if start == 0 && len(filters) == 1 {
			// Arguments are immutable once captured. Clip capacity before later clauses append.
			args = slices.Clip(p.args)
		} else {
			args = append(args, p.args...)
		}
		for j := range p.args {
			if j > 0 {
				if list {
					b.WriteByte(',')
				} else {
					b.WriteString(" AND ")
				}
			}
			d.writeParam(b, start+j+1)
		}
		if list {
			b.WriteByte(')')
		}
	}
	if len(args) > d.budget() {
		return nil, errors.New("query exceeds dialect parameter budget")
	}
	return args, nil
}

// budget leaves room for drivers with conservative SQLite parameter limits.
func (d DB) budget() int {
	if d.cfg.Dialect == SQLite {
		return 999
	}
	return 65535
}

// WhereAny groups filtered queries with OR before applying the outer filters and policy.
// Build each branch from the same unpaged root. Empty branches cannot authorize a write.
func (b Bound[T, K, Q]) WhereAny(branches ...querySource[T]) Q {
	return b.next(filterBranches(b.Query, false, branches))
}

// WhereNot excludes a complete branch. Mandatory visibility predicates remain outside the negation.
func (b Bound[T, K, Q]) WhereNot(branch querySource[T]) Q {
	return b.next(filterBranches(b.Query, true, []querySource[T]{branch}))
}

// literalEmpty can discard a branch only if no sibling needs to compile a child policy.
func literalEmpty(filters []predicate) bool {
	empty := false
	for i := range filters {
		if filters[i].compile != nil {
			return false
		}
		empty = empty || filters[i].op == "empty"
	}
	return empty
}

// filterBranches validates every branch before deciding whether the group can restrict a write.
func filterBranches[T any](q Query[T], negate bool, branches []querySource[T]) Query[T] {
	if len(branches) == 0 {
		q.err = errors.New("expected at least one branch")
		return q
	}
	groups := make([][]predicate, 0, len(branches))
	for _, branch := range branches {
		if missingInput(branch) {
			q.err = errors.New("missing filter branch")
			return q
		}
		part := branch.queryHandle()
		if part.err != nil {
			q.err = part.err
			return q
		}
		if part.model != q.model || !part.db.sameSession(q.db) || part.deletedOnly != q.deletedOnly || !part.filtered() || part.limit >= 0 || part.offset != 0 || part.order != "" || part.lock || len(part.loads) > 0 {
			q.err = errors.New("expected filtered branches from the same unpaged root")
			return q
		}
		if terms := predicates(part); !literalEmpty(terms) {
			groups = append(groups, terms)
		}
	}
	if len(groups) == 0 {
		// NOT (id IN an empty set) matches everything and cannot authorize a mutation.
		if negate {
			return q
		}
		return addFilter(q, predicate{op: "empty"})
	}
	return addFilter(q, groupPredicate(groups, negate))
}

// whereDisjunction validates all alternatives before adding a grouped predicate.
func whereDisjunction[T any](q Query[T], expr string, args []any) Query[T] {
	var groups [][]predicate
	for piece := range strings.SplitSeq(expr, " OR ") {
		n := strings.Count(piece, "?")
		if n > len(args) {
			q.err = errors.New("missing predicate arguments")
			return q
		}
		item := q.model.Query(q.db).Where(piece, args[:n]...)
		if item.err != nil {
			q.err = item.err
			return q
		}
		if terms := predicates(item); !literalEmpty(terms) {
			groups = append(groups, terms)
		}
		args = args[n:]
	}
	if len(args) != 0 {
		q.err = errors.New("extra predicate arguments")
		return q
	}
	if len(groups) == 0 {
		return addFilter(q, predicate{op: "empty"})
	}
	// An empty exclusion matches everything. Validate all branches first,
	// then drop the entire disjunction so it cannot authorize a write.
	for _, group := range groups {
		if len(group) == 0 {
			return q
		}
	}
	return addFilter(q, disjunction(groups))
}
