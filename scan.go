package orm

import (
	"context"

	"errors"
	"reflect"
	"slices"
)

// Report selects a result type directly or infers it from a sample used for field addresses.
// The sample is never modified.
func (q Query[T]) Report[R any](sample ...*R) Report[T, R] {
	g := Report[T, R]{source: q, paged: q.limit >= 0 || q.offset != 0}
	if q.err != nil {
		return g
	}
	if reflect.TypeFor[R]().Kind() != reflect.Struct || len(sample) > 1 || len(sample) == 1 && sample[0] == nil {
		g.source.err = errors.New("expected a report struct and at most one non-nil sample")
	} else if len(sample) == 1 {
		g.result = sample[0]
	}
	return g
}

// Report projects append-only rows without assuming a primary key.
func (a AppendQuery[T]) Report[R any](sample ...*R) Report[T, R] { return a.q.Report(sample...) }

// First returns sql.ErrNoRows for an empty report, including an explicit zero limit.
func (g Report[T, R]) First(ctx context.Context) (R, error) {
	if g.source.limit != 0 {
		g.source.limit = 1
	}
	return firstRow(g.All(ctx))
}

// All returns complete report rows or a single error, including any callback failure.
func (g Report[T, R]) All(ctx context.Context) ([]R, error) {
	q := g.source
	if q.err != nil {
		return nil, q.err
	}
	if q.model == nil {
		return nil, errColumn
	}
	if len(g.measures) == 0 && g.keys == nil && len(g.having) == 0 && len(g.order) == 0 {
		return ProjectWith[R](ctx, q, g.calculations...)
	}
	if len(g.measures) == 0 || len(g.calculations) != 0 || g.paged || q.lock || q.order != "" || len(q.loads) > 0 {
		return nil, errors.New("grouped reports require measures on an unpaged, unordered query without loads, calculations or locks")
	}
	return readGroups(ctx, g, g.plan, func(row *R, p groupPlan, dest []any) {
		bindReport(reflect.ValueOf(row).Elem(), p.indexes, dest)
	})
}

// Field projects a typed expression into the selected field, even when its name matches a column.
func (g Report[T, R]) Field[V any](source valueColumn[T, V], field *V) Report[T, R] {
	if missingInput(source) {
		g.source.err = errColumn
		return g
	}
	c := source.scalar()
	return g.calculate(c.model.selectAs(c.name, reportFieldName(g.result, field)))
}

// OrDefault substitutes a bound fallback for a null input.
func (g Report[T, R]) OrDefault[V any](source valueColumn[T, *V], fallback V, field *V) Report[T, R] {
	if missingInput(source) {
		g.source.err = errColumn
		return g
	}
	c := source.scalar()
	return g.calculate(c.model.selectAs("COALESCE("+c.name+",?)", reportFieldName(g.result, field), fallback))
}

// calculate keeps independently derived projections from sharing writable slice capacity.
func (g Report[T, R]) calculate(c Calculation[T]) Report[T, R] {
	g.calculations = append(slices.Clip(g.calculations), c)
	return g
}

// WithCount counts matching children, including zero when no children are visible.
func (g Report[T, R]) WithCount[C any](path Path[T, C], field ...*int64) Report[T, R] {
	return g.related(path, "COUNT", "Count", nil, field)
}

// WithExists reports whether at least one child matches.
func (g Report[T, R]) WithExists[C any](path Path[T, C], field ...*bool) Report[T, R] {
	return g.related(path, "EXISTS", "Exists", nil, field)
}

// WithSum preserves SQL NULL for an empty set of child values.
func (g Report[T, R]) WithSum[C any, V number](path Path[T, C], c comparableColumn[C, V], field ...**V) Report[T, R] {
	return g.related(path, "SUM", "Sum", c, field)
}

// WithAvg returns a nullable average even when the source contains integers.
func (g Report[T, R]) WithAvg[C any, V number](path Path[T, C], c comparableColumn[C, V], field ...**float64) Report[T, R] {
	return g.related(path, "AVG", "Avg", c, field)
}

// WithMin selects the smallest non-null child value.
func (g Report[T, R]) WithMin[C, V any](path Path[T, C], c comparableColumn[C, V], field ...**V) Report[T, R] {
	return g.related(path, "MIN", "Min", c, field)
}

// WithMax selects the largest non-null child value.
func (g Report[T, R]) WithMax[C, V any](path Path[T, C], c comparableColumn[C, V], field ...**V) Report[T, R] {
	return g.related(path, "MAX", "Max", c, field)
}

// related validates inferred field types before database/sql can silently convert a result.
func (g Report[T, R]) related[C, V any](p Path[T, C], fn, suffix string, c column[C], fields []*V) Report[T, R] {
	if g.source.err != nil {
		return g
	}
	if err := p.loadError(); err != nil {
		g.source.err = err
		return g
	}
	var column string
	if fn != "COUNT" && fn != "EXISTS" {
		column = columnName(p.child.model, c)
		if column == "" {
			g.source.err = errColumn
			return g
		}
	}
	var name string
	switch len(fields) {
	case 0:
		if p.name != "" {
			name = p.name + suffix
		}
	case 1:
		name = reportFieldName(g.result, fields[0])
	}
	if name == "" {
		g.source.err = errors.New("expected a named relationship or one exported field from this report")
		return g
	}
	calc := p.calculation(fn, column, name)
	calc.expected = reflect.TypeFor[V]()
	return g.calculate(calc)
}

// InsertRelated checks the owner's visibility and derives the child's foreign key.
func (b Bound[T, K, Q]) InsertRelated[C any](ctx context.Context, id K, path Path[T, C], child C) (C, error) {
	return InsertRelated(ctx, b, id, path, child)
}

// Sum totals non-null numeric values in each group.
func (g Report[T, R]) Sum[V number](c comparableColumn[T, V], field ...*V) Report[T, R] {
	return g.aggregate("SUM", c, field)
}

// Avg averages non-null numeric values in each group.
func (g Report[T, R]) Avg[V number](c comparableColumn[T, V], field ...*float64) Report[T, R] {
	return g.aggregate("AVG", c, field)
}

// Min selects the smallest non-null value in each group.
func (g Report[T, R]) Min[V any](c comparableColumn[T, V], field ...*V) Report[T, R] {
	return g.aggregate("MIN", c, field)
}

// Max selects the largest non-null value in each group.
func (g Report[T, R]) Max[V any](c comparableColumn[T, V], field ...*V) Report[T, R] {
	return g.aggregate("MAX", c, field)
}

// aggregate infers the output from the column unless the caller supplies one alias.
func (g Report[T, R]) aggregate[V any](fn string, c column[T], fields []*V) Report[T, R] {
	m := measure[T]{function: fn, model: g.source.model, column: columnName(g.source.model, c), expected: reflect.TypeFor[V]()}
	if len(fields) > 1 || m.column == "" {
		g.source.err = errColumn
		return g
	}
	if len(fields) == 1 {
		m.field = fields[0]
	}
	return g.appendMeasure(m)
}

// Having restricts groups by a typed comparison against one measure.
func (g Report[T, R]) Having[V any](field *V, op Operator, value V) Report[T, R] {
	if op == 0 || int(op) >= len(comparisonOps) {
		g.source.err = errors.New("invalid comparison operator")
		return g
	}
	return g.addHaving(comparison{field, comparisonOps[op], value})
}

// HavingAtLeast includes groups whose selected measure reaches the threshold.
func (g Report[T, R]) HavingAtLeast[V any](field *V, value V) Report[T, R] {
	return g.Having(field, GE, value)
}

// OrderBy appends an ascending group sort key.
func (g Report[T, R]) OrderBy[V any](field *V) Report[T, R] {
	g.order = append(slices.Clip(g.order), reportOrder{field, false})
	return g
}

// OrderByDesc appends a descending group sort key.
func (g Report[T, R]) OrderByDesc[V any](field *V) Report[T, R] {
	g.order = append(slices.Clip(g.order), reportOrder{field, true})
	return g
}
