package native

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

type predicate struct {
	column, op   string
	args         []any
	alternatives [][]predicate
	selectKeys   func(context.Context, DB, *strings.Builder, []any) ([]any, error)
}

// Where accepts mapped comparisons. Disjunctions are grouped before adding mandatory filters.
func (q Query[T]) Where(expr string, args ...any) Query[T] {
	if strings.Contains(expr, " OR ") {
		var groups [][]predicate
		for _, piece := range strings.Split(expr, " OR ") {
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
			groups = append(groups, item.filters)
			args = args[n:]
		}
		if len(args) != 0 {
			q.err = errors.New("extra predicate arguments")
			return q
		}
		return q.add(predicate{alternatives: groups})
	}
	col, op, _ := strings.Cut(expr, " ")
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
				return q.set(col, args[0], op == "NOT IN ?")
			}
		}
		valid = len(args) > 0
	}
	if !valid || !slices.Contains(q.model.Columns, col) {
		q.err = fmt.Errorf("unsupported predicate %q", expr)
		return q
	}
	return q.add(predicate{column: col, op: op, args: cloneArgs(args)})
}

// cloneArgs owns byte buffers that callers may reuse before query execution.
func cloneArgs(args []any) []any {
	return ownBuffers(slices.Clone(args))
}

// ownBuffers snapshots binary values in an already private argument list.
func ownBuffers(out []any) []any {
	for i, v := range out {
		if b, ok := v.([]byte); ok {
			out[i] = slices.Clone(b)
		}
	}
	return out
}

// add makes branches independent even when the old slice had spare capacity.
func (q Query[T]) add(p predicate) Query[T] { q.filters = append(slices.Clip(q.filters), p); return q }

// set distinguishes the empty inclusion set from a dangerous empty exclusion.
func (q Query[T]) set(column string, values any, exclude bool) Query[T] {
	v := reflect.ValueOf(values)
	if !v.IsValid() || v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		q.err = errors.New("expected a mapped column and slice")
		return q
	}
	args := make([]any, v.Len())
	for i := range args {
		args[i] = v.Index(i).Interface()
	}
	return q.ownedSet(column, args, exclude)
}

// ownedSet avoids copying argument lists assembled in the loader or boxed by set.
func (q Query[T]) ownedSet(column string, args []any, exclude bool) Query[T] {
	if !slices.Contains(q.model.Columns, column) {
		q.err = errors.New("expected a mapped column and slice")
		return q
	}
	if len(args) == 0 {
		if exclude {
			return q
		}
		return q.add(predicate{op: "empty"})
	}
	op := "IN ?"
	if exclude {
		op = "NOT IN ?"
	}
	return q.add(predicate{column: column, op: op, args: ownBuffers(args)})
}

// WhereIn accepts typed slices without forcing callers to box each element.
func (b Bound[T, K, Q]) WhereIn(column string, values any) Q {
	return b.next(b.Query.set(column, values, false))
}

// WhereNotIn treats an empty exclusion as no additional condition.
func (b Bound[T, K, Q]) WhereNotIn(column string, values any) Q {
	return b.next(b.Query.set(column, values, true))
}

// WhereIDs groups compound predicates to preserve key correspondence.
func (b Bound[T, K, Q]) WhereIDs(ids []K) Q {
	if len(ids) == 0 {
		return b.next(b.Query.add(predicate{op: "empty"}))
	}
	keys := b.model.keys()
	if len(keys) == 1 {
		return b.WhereIn(keys[0], ids)
	}
	groups := make([][]predicate, len(ids))
	for i, id := range ids {
		alt := b
		alt.Query = b.model.Query(b.db)
		item := alt.byKey(id)
		if item.err != nil {
			return b.next(item)
		}
		groups[i] = item.filters
	}
	return b.next(b.Query.add(predicate{alternatives: groups}))
}

// filtersSQL numbers placeholders after preceding assignments or subqueries.
func (q Query[T]) filtersSQL(ctx context.Context, b *strings.Builder, args []any) ([]any, error) {
	if len(q.filters) == 0 {
		return args, nil
	}
	b.WriteString(" WHERE ")
	return writeFilters(ctx, q.db, b, q.filters, args)
}

// writeFilters compiles an OR of AND groups with explicit parentheses.
func writeFilters(ctx context.Context, d DB, b *strings.Builder, filters []predicate, args []any) ([]any, error) {
	if len(filters) > 1 {
		n := 0
		for _, p := range filters {
			n += len(p.args)
		}
		args = slices.Grow(args, n)
	}
	for i, p := range filters {
		if i > 0 {
			b.WriteString(" AND ")
		}
		if p.op == "empty" {
			b.WriteString("1=0")
			continue
		}
		if len(p.alternatives) > 0 {
			b.WriteByte('(')
			for j, group := range p.alternatives {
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
			continue
		}
		if err := d.writeIdentifier(b, p.column); err != nil {
			return nil, err
		}
		b.WriteByte(' ')
		op, _, _ := strings.Cut(p.op, "?")
		b.WriteString(op)
		if p.selectKeys != nil {
			b.WriteByte('(')
			var err error
			args, err = p.selectKeys(ctx, d, b, args)
			if err != nil {
				return nil, err
			}
			b.WriteByte(')')
			continue
		}
		list := p.op == "IN ?" || p.op == "NOT IN ?"
		if list {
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
			b.WriteString(d.param(start + j + 1))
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
