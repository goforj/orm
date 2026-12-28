package orm

import (
	"slices"
	"strings"
	"sync/atomic"
)

// filterPlan stores a validated selection or mutation in its operation's
// own slot. The compiler checks the dialect's bind limit before publication.
type filterPlan struct {
	dialect                  Dialect
	table, order, text       string
	columns                  []string
	terms                    []filterTerm
	limit, offset, arguments int
	distinct                 bool
}

// filterTerm excludes values and callbacks from the shared plan.
type filterTerm struct {
	column, op string
	arity      int
}

// matches checks the complete shape after routing, policy and soft-delete
// filters. Compiled expressions must run even if their labels happen to match.
func (p *filterPlan) matches[T any](q *Query[T], d DB, table string, cols []string, filters []predicate) bool {
	if p.dialect != d.cfg.Dialect || p.table != table || p.order != q.order ||
		p.limit != q.limit || p.offset != q.offset || p.distinct != q.distinct ||
		len(p.terms) != len(filters) || !slices.Equal(p.columns, cols) {
		return false
	}
	for i, f := range filters {
		if f.compile != nil || p.terms[i] != (filterTerm{f.column, f.op, len(f.args)}) {
			return false
		}
	}
	return true
}

// bind appends the current filter values after any execution-owned assignments.
// A read or delete can borrow a lone immutable filter without copying it.
func (p *filterPlan) bind(args []any, filters []predicate) []any {
	if len(args) == 0 && len(filters) == 1 {
		return slices.Clip(filters[0].args)
	}
	args = slices.Grow(args, p.arguments-len(args))
	for _, f := range filters {
		args = append(args, f.args...)
	}
	return args
}

// rememberFilters detaches bounded metadata from user storage. Different
// shapes fall back to compilation without evicting the first plan.
func rememberFilters[T any](slot *atomic.Pointer[filterPlan], q *Query[T], d DB, table string, cols []string, filters []predicate, text string, arguments int) {
	if len(text) > 4096 || len(cols) > 256 || len(filters) > 32 || len(q.order) > 4096 {
		return
	}
	for _, f := range filters {
		if f.compile != nil || f.op == "empty" {
			return
		}
	}
	p := &filterPlan{
		dialect: Dialect(strings.Clone(string(d.cfg.Dialect))),
		table:   strings.Clone(table), order: strings.Clone(q.order), text: text,
		limit: q.limit, offset: q.offset, distinct: q.distinct, arguments: arguments,
		columns: make([]string, len(cols)), terms: make([]filterTerm, len(filters)),
	}
	for i, name := range cols {
		p.columns[i] = strings.Clone(name)
	}
	for i, f := range filters {
		p.terms[i] = filterTerm{strings.Clone(f.column), strings.Clone(f.op), len(f.args)}
	}
	slot.CompareAndSwap(nil, p)
}
