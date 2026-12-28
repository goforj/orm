package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Report selects a result type directly or infers it from a sample used for field addresses.
// Fields marked `db:"-"` stay out of the projection. The sample is never modified.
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
	grouped, err := g.grouped()
	if err != nil {
		return nil, err
	}
	if !grouped {
		return projectRows[R](ctx, g.source, g.calculations, reportField)
	}
	return readGroups(ctx, g, g.plan, func(row *R, p groupPlan, dest []any) {
		bindReport(reflect.ValueOf(row).Elem(), p.indexes, dest)
	})
}

// grouped keeps report validation identical for inspection and execution.
func (g Report[T, R]) grouped() (bool, error) {
	q := g.source
	if q.err != nil {
		return false, q.err
	}
	if q.model == nil {
		return false, errColumn
	}
	if len(g.measures) == 0 && g.keys == nil && len(g.having) == 0 && len(g.order) == 0 {
		return false, nil
	}
	switch {
	case len(g.measures) == 0 && g.keys == nil:
		return false, errors.New("group ordering and filters require GroupBy or an aggregate")
	case len(g.calculations) > 0:
		return false, errors.New("grouped report cannot include projected calculations")
	case g.paged:
		return false, errors.New("apply Limit and Offset to the grouped report instead of the source query")
	}
	q.limit, q.offset = -1, 0
	return true, aggregateScope(&q)
}

// Inspect returns the parameterized statement and argument count that All would use.
func (g Report[T, R]) Inspect(ctx context.Context) (string, int, error) {
	grouped, err := g.grouped()
	if err != nil {
		return "", 0, err
	}
	if grouped {
		return g.inspectGroups(ctx, g.plan)
	}
	cols, _, err := reportLayout(g.source, reflect.TypeFor[R](), g.calculations, reportField)
	if err != nil {
		return "", 0, err
	}
	return inspectFields(ctx, g.source, cols, g.calculations)
}

// Field keeps the source field name unless a result field supplies an alias.
func (g Report[T, R]) Field[V any](source valueColumn[T, V], field ...*V) Report[T, R] {
	if missingInput(source) {
		g.source.err = errColumn
		return g
	}
	c := source.scalar()
	return g.projectField(c.model, c.name, c.name, field)
}

// OrDefault replaces SQL NULL with a bound value in the projected row.
func (g Report[T, R]) OrDefault[V any](source valueColumn[T, *V], fallback V, field ...*V) Report[T, R] {
	if missingInput(source) {
		g.source.err = errColumn
		return g
	}
	c := source.scalar()
	return g.projectField(c.model, "COALESCE("+c.name+",?)", c.name, field, pointerArgument(fallback))
}

// projectField checks the result type before the driver can coerce a computed value.
func (g Report[T, R]) projectField[V any](model *Model[T], expression, column string, fields []*V, args ...any) Report[T, R] {
	if g.source.err != nil {
		return g
	}
	var name string
	switch len(fields) {
	case 0:
		name = inferredField[R]("", column)
	case 1:
		name = reportFieldName(g.result, fields[0])
	}
	if model == nil || model != g.source.model {
		g.source.err = errColumn
		return g
	}
	if name == "" {
		g.source.err = fmt.Errorf("expected one exported field on %s for %s", reflect.TypeFor[R](), expression)
		return g
	}
	calc := model.selectAs(expression, name, args...)
	calc.expected = reflect.TypeFor[V]()
	return g.calculate(calc)
}

// inferredField rejects ambiguous spellings instead of relying on struct declaration order.
func inferredField[R any](prefix, column string) string {
	typ := reflect.TypeFor[R]()
	if typ.Kind() != reflect.Struct || prefix == "" && column == "" {
		return ""
	}
	column = scalarName(column)
	var name string
	for i := range typ.NumField() {
		f := typ.Field(i)
		rest, ok := strings.CutPrefix(f.Name, prefix)
		if !ok || !reportField(f) || (rest != "" && !reportColumn(strings.ReplaceAll(rest, "_", ""), column)) {
			continue
		}
		if name != "" {
			return ""
		}
		name = f.Name
	}
	return name
}

// calculate keeps independently derived projections from sharing writable slice capacity.
func (g Report[T, R]) calculate(c Calculation[T]) Report[T, R] {
	g.calculations = append(slices.Clip(g.calculations), c)
	return g
}

// WithCount counts matching children, including zero when no children are visible.
// Without an explicit alias it uses the path name plus Count, or the only unmapped field if it is int64.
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

// singleResultField allows a custom alias only when the model leaves one exact destination.
// Never use field order, driver conversions or the contents of a filter to choose a field.
func singleResultField[R, V any](columns []string) string {
	typ := reflect.TypeFor[R]()
	if typ.Kind() != reflect.Struct {
		return ""
	}
	var name string
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !reportField(f) {
			continue
		}
		col, err := mappedReportColumn(f.Name, columns)
		if err != nil {
			return ""
		}
		if col != "" {
			continue
		}
		if name != "" || f.Type != reflect.TypeFor[V]() {
			return ""
		}
		name = f.Name
	}
	return name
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
			name = inferredField[R](p.name+suffix, column)
			if name == "" && g.source.model != nil {
				name = singleResultField[R, V](g.source.model.Columns)
			}
			if name == "" {
				g.source.err = fmt.Errorf("expected %s%s or one unmapped %s field on %s for %s", p.name, suffix, reflect.TypeFor[V](), reflect.TypeFor[R](), fn)
				return g
			}
		}
	case 1:
		name = reportFieldName(g.result, fields[0])
	}
	if name == "" {
		g.source.err = errors.New("expected a named relationship or one exported field from this report")
		return g
	}
	calc := p.relatedCalculation(fn, column, name)
	calc.expected = reflect.TypeFor[V]()
	return g.calculate(calc)
}

// InsertRelated checks the owner's visibility and derives the child's foreign key.
func (b Bound[T, K, Q]) InsertRelated[C any](ctx context.Context, id K, path Path[T, C], child C) (C, error) {
	return InsertRelated(ctx, b, id, path, child)
}

// Having restricts groups by a typed comparison against one measure.
func (g Report[T, R]) Having[V any](field *V, op Operator, value V) Report[T, R] {
	if op == 0 || int(op) >= len(comparisonOps) {
		g.source.err = errors.New("invalid comparison operator")
		return g
	}
	return g.addHaving(comparison{field, comparisonOps[op], value})
}

// HavingAtLeast selects groups with at least n rows, regardless of nullable measures.
func (g Report[T, R]) HavingAtLeast(n int64) Report[T, R] {
	return g.addHaving(comparison{op: ">=", value: n})
}

// OrderByCountDesc ranks by count, using grouping keys in report order to break ties.
func (g Report[T, R]) OrderByCountDesc() Report[T, R] {
	g.order = append(slices.Clip(g.order), reportOrder{desc: true})
	return g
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
