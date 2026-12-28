package orm

import (
	"slices"
	"strings"
)

// readPlan holds one selection per generated mapping or relationship. The ordinary
// compiler validates it before publication, including the dialect's bind limit.
type readPlan struct {
	dialect                  Dialect
	table, order, text       string
	columns                  []string
	terms                    []readTerm
	limit, offset, arguments int
	distinct                 bool
}

// readTerm excludes values and callbacks from the shared plan.
type readTerm struct {
	column, op string
	arity      int
}

// matches checks the complete shape after routing, policy and soft-delete
// filters. Compiled expressions must run even if their labels happen to match.
func (p *readPlan) matches[T any](q *Query[T], d DB, table string, cols []string, filters []predicate) bool {
	if p.dialect != d.cfg.Dialect || p.table != table || p.order != q.order ||
		p.limit != q.limit || p.offset != q.offset || p.distinct != q.distinct ||
		len(p.terms) != len(filters) || !slices.Equal(p.columns, cols) {
		return false
	}
	for i, f := range filters {
		if f.compile != nil || p.terms[i] != (readTerm{f.column, f.op, len(f.args)}) {
			return false
		}
	}
	return true
}

// bind mirrors writeFilters, borrowing an immutable single term or combining
// the current operands in their original order for the duration of the read.
func (p *readPlan) bind(filters []predicate) []any {
	if len(filters) == 1 {
		return slices.Clip(filters[0].args)
	}
	if p.arguments == 0 {
		return nil
	}
	args := make([]any, 0, p.arguments)
	for _, f := range filters {
		args = append(args, f.args...)
	}
	return args
}

// rememberRead detaches bounded metadata from user storage. A different shape
// falls back to compilation without evicting this mapping's first plan.
func (q *Query[T]) rememberRead(d DB, table string, cols []string, filters []predicate, text string, arguments int) {
	if len(text) > 4096 || len(cols) > 256 || len(filters) > 32 || len(q.order) > 4096 {
		return
	}
	for _, f := range filters {
		if f.compile != nil || f.op == "empty" {
			return
		}
	}
	p := &readPlan{
		dialect: Dialect(strings.Clone(string(d.cfg.Dialect))),
		table:   strings.Clone(table), order: strings.Clone(q.order), text: text,
		limit: q.limit, offset: q.offset, distinct: q.distinct, arguments: arguments,
		columns: make([]string, len(cols)), terms: make([]readTerm, len(filters)),
	}
	for i, name := range cols {
		p.columns[i] = strings.Clone(name)
	}
	for i, f := range filters {
		p.terms[i] = readTerm{strings.Clone(f.column), strings.Clone(f.op), len(f.args)}
	}
	q.plans.read.CompareAndSwap(nil, p)
}
