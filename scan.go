package orm

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
)

// Report describes a read-only projection. Its field pointers identify output columns.
type Report[T any] struct {
	source       Query[T]
	result       any
	calculations []Calculation[T]
	keys         []string
	measures     []measure[T]
	having       []comparison
	order        []reportOrder
	paged        bool
}

// Report binds field addresses for aliases and aggregates without writing into sample.
func (q Query[T]) Report(sample any) Report[T] {
	v := reflect.ValueOf(sample)
	if q.err == nil && (v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct) {
		q.err = errors.New("expected a pointer to a report struct")
	}
	return Report[T]{source: q, result: sample, paged: q.limit >= 0 || q.offset != 0}
}

// Scan selects the exported fields of a result slice, including optional computed columns.
// Use All to load models and their relationships.
func (q Query[T]) Scan(ctx context.Context, dest any, calculations ...Calculation[T]) error {
	return Report[T]{source: q, calculations: calculations}.Scan(ctx, dest)
}

// Scan replaces a slice of report structs only after the cursor and callbacks succeed.
func (g Report[T]) Scan(ctx context.Context, dest any, calculations ...Calculation[T]) error {
	if len(calculations) != 0 {
		g.calculations = append(slices.Clip(g.calculations), calculations...)
	}
	q := g.source
	if q.err != nil {
		return q.err
	}
	v := reflect.ValueOf(dest)
	if q.model == nil || v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Slice || v.Elem().Type().Elem().Kind() != reflect.Struct {
		return errors.New("expected a pointer to a slice of report structs")
	}
	slice := v.Elem().Type()
	typ := slice.Elem()
	if g.result != nil && reflect.TypeOf(g.result).Elem() != typ {
		return errors.New("scan row must match the report struct")
	}
	var cols []string
	var indexes []int
	op := "select"
	grouped := len(g.measures) > 0 || g.keys != nil || len(g.having) > 0 || len(g.order) > 0
	if grouped {
		if g.result == nil || len(g.measures) == 0 || len(g.calculations) != 0 || g.paged || q.lock || q.order != "" || len(q.loads) > 0 {
			return errors.New("grouped reports require measures on an unpaged, unordered query without loads, calculations or locks")
		}
		op = "aggregate"
	} else {
		var err error
		cols, indexes, err = q.reportLayout(typ, g.calculations)
		if err != nil {
			return err
		}
	}
	var out reflect.Value
	err := q.db.run(ctx, q.model.Name, op, q.lock, false, func(ctx context.Context, d DB, e *Event) error {
		var text string
		var args []any
		var err error
		if grouped {
			p, planErr := g.plan(d)
			if planErr != nil {
				return planErr
			}
			indexes = p.indexes
			text, args, err = g.statement(ctx, d, p)
		} else {
			secured, secureErr := q.secure(ctx, d, false)
			if secureErr != nil {
				return secureErr
			}
			text, args, err = secured.selectFields(ctx, d, "", false, cols, g.calculations)
		}
		if err != nil {
			return err
		}
		rows, err := d.conn().QueryContext(ctx, text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out, err = scanRows(rows, slice, indexes, max(q.hint, min(256, q.limit)))
		if err != nil {
			return err
		}
		e.Rows = int64(out.Len())
		if reflect.PointerTo(typ).Implements(reflect.TypeFor[AfterFinder]()) {
			for i := range out.Len() {
				if err := out.Index(i).Addr().Interface().(AfterFinder).AfterFind(ctx, d.callback(*e)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		v.Elem().Set(out)
	}
	return err
}

// scanRows grows a private slice in place so reflection needs no per-row allocation.
func scanRows(rows *sql.Rows, slice reflect.Type, indexes []int, capacity int) (reflect.Value, error) {
	out := reflect.New(slice).Elem()
	out.Grow(capacity)
	fields := make([]any, len(indexes))
	for rows.Next() {
		n := out.Len()
		if n == out.Cap() {
			out.Grow(1)
		}
		out.SetLen(n + 1)
		bindReport(out.Index(n), indexes, fields)
		if err := rows.Scan(fields...); err != nil {
			return reflect.Value{}, err
		}
	}
	if out.IsNil() {
		out = reflect.MakeSlice(slice, 0, 0)
	}
	return out, rows.Err()
}

// reportPath keeps the owner type visible while allowing different children on one report.
type reportPath[T any] interface {
	loadError() error
	relatedCalculation(string, string, relatedInput, string) Calculation[T]
}

// relatedInput admits only column selectors and their typed aliases.
type relatedInput interface{ relatedField() any }

// relatedField uses the generated relationship name for an unaliased calculation.
func (c Column[T, V]) relatedField() any { return nil }

// relatedField preserves the alias chosen by the caller.
func (m measure[T]) relatedField() any { return m.field }

// relatedCalculation checks the child mapping before compiling a correlated subquery.
func (p Path[P, C]) relatedCalculation(fn, suffix string, input relatedInput, field string) Calculation[P] {
	var column string
	if input != nil {
		c, ok := input.(resultColumn[C])
		if !ok || missingInput(c) {
			return Calculation[P]{}
		}
		m := c.result()
		if m.model == nil || m.model != p.child.model {
			return Calculation[P]{}
		}
		column = m.column
	}
	if field == "" {
		if p.name == "" {
			return Calculation[P]{}
		}
		field = p.name + suffix
	}
	return p.calculation(fn, column, field)
}

// related binds an explicit alias to this report or leaves the generated default intact.
func (g Report[T]) related(path reportPath[T], fn, suffix string, input relatedInput, field any) Report[T] {
	if g.source.err != nil {
		return g
	}
	if missingInput(path) {
		g.source.err = errors.New("expected a relationship path")
		return g
	}
	if err := path.loadError(); err != nil {
		g.source.err = err
		return g
	}
	var name string
	if field != nil {
		name = reportFieldName(g.result, field)
		if name == "" {
			g.source.err = errors.New("expected an exported field from this report")
			return g
		}
	}
	calc := path.relatedCalculation(fn, suffix, input, name)
	if calc.compile == nil {
		g.source.err = errors.New("expected a named relationship or report alias and a matching child column")
		return g
	}
	g.calculations = append(slices.Clip(g.calculations), calc)
	return g
}

// WithCount selects the number of visible children into the relationship's Count field.
func (q Query[T]) WithCount(path reportPath[T]) Report[T] {
	return Report[T]{source: q}.WithCount(path)
}

// WithExists selects whether the relationship has a visible match.
func (q Query[T]) WithExists(path reportPath[T]) Report[T] {
	return Report[T]{source: q}.WithExists(path)
}

// WithCount optionally directs the count into an int64 field on the report.
func (g Report[T]) WithCount(path reportPath[T], field ...*int64) Report[T] {
	return withTarget(g, path, "COUNT", "Count", field)
}

// WithExists optionally directs the existence check into a bool field on the report.
func (g Report[T]) WithExists(path reportPath[T], field ...*bool) Report[T] {
	return withTarget(g, path, "EXISTS", "Exists", field)
}

// withTarget distinguishes omitted aliases from invalid or multiple pointers.
func withTarget[T, V any](g Report[T], path reportPath[T], fn, suffix string, fields []*V) Report[T] {
	var field any
	switch len(fields) {
	case 0:
	case 1:
		field = fields[0]
	default:
		g.source.err = errors.New("expected at most one report field")
		return g
	}
	return g.related(path, fn, suffix, nil, field)
}

// withValue resolves the alias only after checking for a typed nil selector.
func (g Report[T]) withValue(path reportPath[T], fn, suffix string, input relatedInput) Report[T] {
	if missingInput(input) {
		g.source.err = errColumn
		return g
	}
	return g.related(path, fn, suffix, input, input.relatedField())
}

// WithSum totals visible child values for each parent.
func (q Query[T]) WithSum(path reportPath[T], input relatedInput) Report[T] {
	return Report[T]{source: q}.WithSum(path, input)
}

// WithSum adds a related sum to this projection, preserving SQL NULL for empty sets.
func (g Report[T]) WithSum(path reportPath[T], input relatedInput) Report[T] {
	return g.withValue(path, "SUM", "Sum", input)
}

// WithAvg selects the average visible child value per parent.
func (q Query[T]) WithAvg(path reportPath[T], input relatedInput) Report[T] {
	return Report[T]{source: q}.WithAvg(path, input)
}

// WithAvg adds a related average to this projection, preserving SQL NULL for empty sets.
func (g Report[T]) WithAvg(path reportPath[T], input relatedInput) Report[T] {
	return g.withValue(path, "AVG", "Avg", input)
}

// WithMin selects the minimum visible child value per parent.
func (q Query[T]) WithMin(path reportPath[T], input relatedInput) Report[T] {
	return Report[T]{source: q}.WithMin(path, input)
}

// WithMin adds a related minimum to this projection, preserving SQL NULL for empty sets.
func (g Report[T]) WithMin(path reportPath[T], input relatedInput) Report[T] {
	return g.withValue(path, "MIN", "Min", input)
}

// WithMax selects the maximum visible child value per parent.
func (q Query[T]) WithMax(path reportPath[T], input relatedInput) Report[T] {
	return Report[T]{source: q}.WithMax(path, input)
}

// WithMax adds a related maximum to this projection, preserving SQL NULL for empty sets.
func (g Report[T]) WithMax(path reportPath[T], input relatedInput) Report[T] {
	return g.withValue(path, "MAX", "Max", input)
}
