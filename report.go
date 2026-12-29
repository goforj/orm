package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// Calculation maps a typed relationship to an exported field on a report row.
type Calculation[P any] struct {
	field         string
	storageColumn string
	session       *DB
	allowMapped   bool
	expected      reflect.Type
	compile       func(context.Context, DB, *Model[P], []any) (string, []any, error)
}

// Count includes parents with zero visible matches.
func (p Path[P, C]) Count(field string) Calculation[P] { return p.calculation("COUNT", "", field) }

// Exists tests for a visible match without loading any children.
func (p Path[P, C]) Exists(field string) Calculation[P] { return p.calculation("EXISTS", "", field) }

// Sum adds non-null child values. Use a nullable destination for empty groups.
func (p Path[P, C]) Sum(column, field string) Calculation[P] {
	return p.calculation("SUM", column, field)
}

// Avg averages non-null child values. Use a nullable destination for empty groups.
func (p Path[P, C]) Avg(column, field string) Calculation[P] {
	return p.calculation("AVG", column, field)
}

// Min selects the smallest visible child value.
func (p Path[P, C]) Min(column, field string) Calculation[P] {
	return p.calculation("MIN", column, field)
}

// Max selects the largest visible child value.
func (p Path[P, C]) Max(column, field string) Calculation[P] {
	return p.calculation("MAX", column, field)
}

// calculation keeps the string API limited to individual column names.
func (p Path[P, C]) calculation(fn, column, field string) Calculation[P] {
	if column != "" && !validIdentifier(column) {
		return Calculation[P]{field: field}
	}
	return p.relatedCalculation(fn, column, field)
}

// relatedCalculation shares typed aggregate expressions with grouped reports.
func (p Path[P, C]) relatedCalculation(fn, column, field string) Calculation[P] {
	session, pathErr := p.loadScope()
	return Calculation[P]{field: field, session: session, compile: func(ctx context.Context, d DB, m *Model[P], args []any) (string, []any, error) {
		if pathErr != nil {
			return "", nil, pathErr
		}
		c := p.child
		if c.model == nil || p.limit >= 0 || c.order != "" || len(p.children) > 0 || len(m.keys()) != 1 {
			return "", nil, errors.New("expected a filtered relationship without loads or windows")
		}
		if c.model.transformed(column) {
			return "", nil, errStoredExpression
		}
		local := p.ownerColumn(m)
		if m.transformed(local) || m.transformed(p.parentKind) || c.model.transformed(p.remote) {
			return "", nil, errStoredExpression
		}
		if !slices.Contains(m.Columns, local) {
			return "", nil, errors.New("unknown owner key")
		}
		key, err := d.quote(local)
		if err != nil {
			return "", nil, err
		}
		owner := "__orm_parent." + key
		expr := "COUNT(*)"
		if fn == "EXISTS" {
			expr = "1"
		} else if fn != "COUNT" {
			expr, err = (measure{function: fn, column: column}).expression(d, c.model.Columns)
			if err != nil {
				return "", nil, err
			}
		}
		if p.through != nil {
			var links string
			links, args, err = p.through(ctx, d, owner, args)
			if err != nil {
				return "", nil, err
			}
			owner = " IN (" + links + ")"
		} else {
			owner = "=" + owner
		}
		text, args, err := correlated(ctx, d, c, expr, p.remote, owner, args)
		if err != nil {
			return "", nil, err
		}
		if p.parentKind != "" {
			if !slices.Contains(m.Columns, p.parentKind) {
				return "", nil, errors.New("unknown owner discriminator")
			}
			kind, err := d.quote(p.parentKind)
			if err != nil {
				return "", nil, err
			}
			args = append(args, p.kind)
			text += " AND __orm_parent." + kind + "=" + d.param(len(args))
		}
		if len(args) > d.budget() {
			return "", nil, errors.New("query exceeds dialect parameter budget")
		}
		if fn == "EXISTS" {
			return "EXISTS (" + text + ")", args, nil
		}
		return "(" + text + ")", args, nil
	}}
}

// correlated applies each table's policy in its own scope, including intermediate pivot rows.
func correlated[T any](ctx context.Context, d DB, q Query[T], expr, remote, condition string, args []any) (string, []any, error) {
	if !slices.Contains(q.model.Columns, remote) {
		return "", nil, errors.New("unknown relationship key")
	}
	col, err := d.quote(remote)
	if err != nil {
		return "", nil, err
	}
	q, err = secureQuery(ctx, q, d, false)
	if err != nil {
		return "", nil, err
	}
	table, err := d.table(q.model.Name)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	b.WriteString("SELECT " + expr + " FROM " + table + " AS __orm_child WHERE " + col)
	b.WriteString(condition)
	if q.filtered() {
		b.WriteString(" AND ")
		args, err = writeFilters(ctx, d, &b, predicates(q), args)
	}
	return b.String(), args, err
}

// ProjectWith selects only the named scalar fields and related calculations in one statement.
// Root fields match mapped columns ignoring case and underscores. Calculations name Go fields.
func ProjectWith[R, T any](ctx context.Context, source querySource[T], calculations ...Calculation[T]) ([]R, error) {
	return projectRows[R](ctx, source.queryHandle(), calculations, reflect.StructField.IsExported)
}

// projectRows keeps legacy projections and typed reports on the same scan path.
func projectRows[R, T any](ctx context.Context, q Query[T], calculations []Calculation[T], include func(reflect.StructField) bool) ([]R, error) {
	fields, err := reportProjection[R](q, calculations, include)
	if err != nil {
		return nil, err
	}
	return read(ctx, &q, fields, finishReport[R], calculations, nil)
}

// finishReport preserves projection hooks after the internal binder has filled every destination.
func finishReport[R any](ctx context.Context, d DB, e *Event, result []R, _ []any) error {
	return afterFind(ctx, d, e, result)
}

// projection pairs selected columns with their scan destinations in SQL order.
type projection[R any] struct {
	columns []string
	bind    func(*R, []any)
	reuse   bool
}

// reportProjection permits rebinding on growth only when every field is a plain scalar.
// A scanner may retain its address, and ignored application state can dwarf the selected data.
func reportProjection[R, T any](q Query[T], calculations []Calculation[T], include func(reflect.StructField) bool) (projection[R], error) {
	if q.limit == 0 || q.limit == 1 {
		return reportFields[R](q, calculations, include)
	}
	plain := true
	fields, err := reportFields[R](q, calculations, func(f reflect.StructField) bool {
		selected := include(f)
		plain = plain && selected && plainReportType(f.Type)
		return selected
	})
	fields.reuse = plain && err == nil
	return fields, err
}

// plainReportType excludes named types and fields whose scanner can retain mutable state.
func plainReportType(typ reflect.Type) bool {
	if typ.PkgPath() != "" {
		return false
	}
	switch typ.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String:
		return true
	}
	return false
}

// reportField omits application state from typed projections, joins and aggregates.
func reportField(f reflect.StructField) bool {
	return f.IsExported() && f.Tag.Get("db") != "-"
}

// reportFields resolves names once for a projection or one side of a join.
func reportFields[R, T any](q Query[T], calculations []Calculation[T], include func(reflect.StructField) bool) (projection[R], error) {
	cols, indexes, err := reportLayout(q, reflect.TypeFor[R](), calculations, include)
	if err != nil {
		return projection[R]{}, err
	}
	return projection[R]{columns: cols, bind: func(r *R, dest []any) {
		bindReport(reflect.ValueOf(r).Elem(), indexes, dest)
	}}, nil
}

// bindReport uses SQL order even when computed fields appear first in the struct.
func bindReport(row reflect.Value, indexes []int, dest []any) {
	for i, field := range indexes {
		dest[i] = row.Field(field).Addr().Interface()
	}
}

// reportLayout shares column resolution between named projections, joins and receiver scans.
func reportLayout[T any](q Query[T], typ reflect.Type, calculations []Calculation[T], include func(reflect.StructField) bool) ([]string, []int, error) {
	if q.err != nil {
		return nil, nil, q.err
	}
	if typ.Kind() != reflect.Struct || q.model == nil || len(q.loads) > 0 {
		return nil, nil, errors.New("expected a report struct and a query without eager loads")
	}
	cols := make([]string, 0, typ.NumField())
	indexes := make([]int, 0, typ.NumField())
	targets := make([]int, len(calculations))
	for i, c := range calculations {
		if c.session != nil && !c.session.sameSession(q.db) {
			return nil, nil, errSession
		}
		f, ok := typ.FieldByName(c.field)
		if !ok || !include(f) || len(f.Index) != 1 || c.compile == nil || slices.Contains(targets[:i], f.Index[0]) {
			return nil, nil, fmt.Errorf("invalid calculation field %q", c.field)
		}
		if c.expected != nil && f.Type != c.expected && !reflect.PointerTo(f.Type).Implements(reflect.TypeFor[sql.Scanner]()) {
			return nil, nil, fmt.Errorf("expected %s for %s, got %s", c.expected, f.Name, f.Type)
		}
		targets[i] = f.Index[0]
	}
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !include(f) {
			continue
		}
		column, err := mappedReportColumn(f.Name, q.model.Columns)
		if err != nil {
			return nil, nil, err
		}
		if pos := slices.Index(targets, i); pos >= 0 {
			if column != "" && !calculations[pos].allowMapped {
				return nil, nil, fmt.Errorf("calculation would replace %q", column)
			}
			continue
		}
		if column == "" {
			return nil, nil, fmt.Errorf("unknown report field %q", f.Name)
		}
		cols = append(cols, column)
		indexes = append(indexes, i)
	}
	indexes = append(indexes, targets...)
	if len(indexes) == 0 {
		return nil, nil, errors.New("empty report")
	}
	return cols, indexes, nil
}

// reportColumn compares a field stripped of underscores to a mapped column without
// allocating a normalized copy of every column in a wide table.
func reportColumn(name, column string) bool {
	i := 0
	for j := 0; j < len(column); j++ {
		c := column[j]
		if c == '_' {
			continue
		}
		if i == len(name) {
			return false
		}
		n := name[i]
		if n != c {
			if n >= 128 || c >= 128 {
				return strings.EqualFold(name, strings.ReplaceAll(column, "_", ""))
			}
			if 'A' <= n && n <= 'Z' {
				n += 'a' - 'A'
			}
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if n != c {
				return false
			}
		}
		i++
	}
	return i == len(name)
}

// mappedReportColumn rejects names that normalize to more than one stored column.
func mappedReportColumn(field string, columns []string) (string, error) {
	name := strings.ReplaceAll(field, "_", "")
	var column string
	for _, col := range columns {
		if reportColumn(name, col) {
			if column != "" {
				return "", fmt.Errorf("ambiguous report field %q", field)
			}
			column = col
		}
	}
	return column, nil
}
