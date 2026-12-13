package orm

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"strings"
)

// scalarColumn recognizes a deliberately small SQL grammar with one mapped leaf.
// A depth limit keeps untrusted query descriptions from exhausting the stack.
func scalarColumn(expr string, depth int) (string, bool) {
	if expr == "?" || validIdentifier(expr) {
		return expr, true
	}
	if depth == 8 {
		return "", false
	}
	name, inner, ok := strings.Cut(expr, "(")
	if !ok || !strings.HasSuffix(inner, ")") {
		return "", false
	}
	switch name {
	case "LOWER", "UPPER", "TRIM":
	default:
		return "", false
	}
	return scalarColumn(inner[:len(inner)-1], depth+1)
}

// mappedScalar ensures function arguments cannot escape the model mapping.
func mappedScalar(expr string, columns []string) bool {
	if a, b, ok := coalesceColumns(expr); ok {
		return validIdentifier(a) && validIdentifier(b) && slices.Contains(columns, a) && slices.Contains(columns, b)
	}
	col, ok := scalarColumn(expr, 0)
	return ok && col != "?" && slices.Contains(columns, col)
}

// writeScalar quotes the validated leaf while preserving the supported functions.
func (d DB) writeScalar(b *strings.Builder, expr string) {
	name, inner, ok := strings.Cut(expr, "(")
	if !ok {
		_ = d.writeIdentifier(b, expr)
		return
	}
	b.WriteString(name)
	b.WriteByte('(')
	if name == "COALESCE" {
		first, second, _ := strings.Cut(inner[:len(inner)-1], ",")
		_ = d.writeIdentifier(b, first)
		b.WriteByte(',')
		_ = d.writeIdentifier(b, second)
	} else {
		d.writeScalar(b, inner[:len(inner)-1])
	}
	b.WriteByte(')')
}

// writeOperand preserves SQL normalization around a bound value.
func (d DB) writeOperand(b *strings.Builder, expr string, index int) {
	if expr == "?" {
		d.writeParam(b, index)
		return
	}
	name, inner, _ := strings.Cut(expr, "(")
	b.WriteString(name)
	b.WriteByte('(')
	d.writeOperand(b, inner[:len(inner)-1], index)
	b.WriteByte(')')
}

// parameterScalar accepts the same bounded function grammar with a placeholder leaf.
func parameterScalar(expr string) bool {
	col, ok := scalarColumn(expr, 0)
	return ok && col == "?"
}

// expressionWhere handles uncommon expressions without changing plain comparison compilation.
func (q Query[T]) expressionWhere(expr string, values []any) Query[T] {
	left, op, _ := strings.Cut(expr, " ")
	if !mappedScalar(left, q.model.Columns) {
		q.err = fmt.Errorf("unsupported predicate %q", expr)
		return q
	}
	var rhs string
	list := op == "IN ?" || op == "NOT IN ?"
	switch {
	case op == "IS NULL" || op == "IS NOT NULL":
		if len(values) != 0 {
			q.err = errors.New("unexpected predicate arguments")
			return q
		}
	case list:
		if len(values) == 0 {
			q.err = errors.New("missing predicate arguments")
			return q
		}
		if len(values) == 1 {
			v := reflect.ValueOf(values[0])
			if v.IsValid() && (v.Kind() == reflect.Slice || v.Kind() == reflect.Array) && v.Type().Elem().Kind() != reflect.Uint8 {
				values = make([]any, v.Len())
				for i := range values {
					values[i] = v.Index(i).Interface()
				}
			}
		}
		if len(values) == 0 {
			if op == "NOT IN ?" {
				return q
			}
			return q.add(predicate{op: "empty"})
		}
	case op == "BETWEEN ? AND ?":
		if len(values) != 2 {
			q.err = errors.New("expected two predicate arguments")
			return q
		}
	default:
		operator, operand, _ := strings.Cut(op, " ")
		if !comparisonOperator(operator) || !parameterScalar(operand) || len(values) != 1 {
			q.err = fmt.Errorf("unsupported predicate %q", expr)
			return q
		}
		op, rhs = operator, operand
	}
	args := cloneArgs(values)
	return q.add(predicate{compile: func(_ context.Context, d DB, b *strings.Builder, preceding []any) ([]any, error) {
		if len(preceding)+len(args) > d.budget() {
			return nil, errors.New("query exceeds dialect parameter budget")
		}
		d.writeScalar(b, left)
		b.WriteByte(' ')
		if rhs != "" {
			b.WriteString(op)
			b.WriteByte(' ')
			d.writeOperand(b, rhs, len(preceding)+1)
		} else if list {
			operator, _, _ := strings.Cut(op, "?")
			b.WriteString(operator)
			b.WriteByte('(')
			for i := range args {
				if i > 0 {
					b.WriteByte(',')
				}
				d.writeParam(b, len(preceding)+i+1)
			}
			b.WriteByte(')')
		} else if op == "BETWEEN ? AND ?" {
			b.WriteString("BETWEEN ")
			d.writeParam(b, len(preceding)+1)
			b.WriteString(" AND ")
			d.writeParam(b, len(preceding)+2)
		} else {
			b.WriteString(op)
		}
		if len(preceding) == 0 {
			return slices.Clip(args), nil
		}
		return append(preceding, args...), nil
	}})
}

// comparisonOperator limits column and scalar comparisons to portable operators.
func comparisonOperator(op string) bool {
	switch op {
	case "=", "<>", "<", ">", "<=", ">=", "LIKE":
		return true
	}
	return false
}

// WhereColumn compares two distinct mapped scalar expressions without interpreting values as SQL.
// Identical operands are rejected so a self-comparison cannot authorize an unrestricted write.
func (q Query[T]) WhereColumn(left, operator, right string) Query[T] {
	if q.model == nil || left == right || !comparisonOperator(operator) || !mappedScalar(left, q.model.Columns) || !mappedScalar(right, q.model.Columns) {
		q.err = errors.New("expected mapped comparison operands")
		return q
	}
	return q.add(predicate{compile: func(_ context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		d.writeScalar(b, left)
		b.WriteByte(' ')
		b.WriteString(operator)
		b.WriteByte(' ')
		d.writeScalar(b, right)
		return args, nil
	}})
}

// WhereColumn preserves generated query methods after a mapped column comparison.
func (b Bound[T, K, Q]) WhereColumn(left, operator, right string) Q {
	return b.next(b.Query.WhereColumn(left, operator, right))
}

// sort validates each expression before retaining the immutable order description.
func (q Query[T]) sort(col string, desc bool) Query[T] {
	if q.model == nil {
		q.err = errors.New("unknown sort key")
		return q
	}
	if validIdentifier(col) && slices.Contains(q.model.Columns, col) {
		if q.order != "" {
			q.order += ","
		}
		q.order += col
		if desc {
			q.order += " DESC"
		}
		return q
	}
	return q.sortExpression(col, desc)
}

// sortExpression keeps multi-key parsing off the common single-column path.
func (q Query[T]) sortExpression(col string, desc bool) Query[T] {
	for item := range orderTerms(col) {
		item = strings.TrimSpace(item)
		expr, suffix, _ := strings.Cut(item, " ")
		if !mappedScalar(expr, q.model.Columns) || !validSortSuffix(suffix) || desc && (strings.HasPrefix(suffix, "ASC") || strings.HasPrefix(suffix, "DESC")) {
			q.err = errors.New("unknown sort key")
			return q
		}
	}
	for item := range orderTerms(col) {
		item = strings.TrimSpace(item)
		if desc {
			expr, suffix, _ := strings.Cut(item, " ")
			item = expr + " DESC"
			if suffix != "" {
				item += " " + suffix
			}
		}
		if q.order != "" {
			q.order += ","
		}
		q.order += item
	}
	return q
}

// validSortSuffix excludes arbitrary fragments while allowing explicit null placement.
func validSortSuffix(suffix string) bool {
	switch suffix {
	case "", "ASC", "DESC", "NULLS FIRST", "NULLS LAST", "ASC NULLS FIRST", "ASC NULLS LAST", "DESC NULLS FIRST", "DESC NULLS LAST":
		return true
	}
	return false
}

// writeOrder renders validated sorts and emulates explicit null placement on MySQL.
func (q Query[T]) writeOrder(b *strings.Builder, d DB) {
	if validIdentifier(q.order) {
		_ = d.writeIdentifier(b, q.order)
		return
	}
	if q.order == "" {
		return
	}
	first := true
	for item := range orderTerms(q.order) {
		if !first {
			b.WriteByte(',')
		}
		first = false
		expr, suffix, _ := strings.Cut(item, " ")
		if !strings.Contains(expr, "(") && (suffix == "" || suffix == "DESC") {
			_ = d.writeIdentifier(b, expr)
			if suffix != "" {
				b.WriteString(" DESC")
			}
			continue
		}
		if d.cfg.Dialect == MySQL && strings.Contains(suffix, "NULLS ") {
			d.writeScalar(b, expr)
			b.WriteString(" IS NULL")
			if strings.HasSuffix(suffix, "FIRST") {
				b.WriteString(" DESC")
			}
			b.WriteByte(',')
			suffix, _, _ = strings.Cut(suffix, "NULLS ")
			suffix = strings.TrimSpace(suffix)
		}
		d.writeScalar(b, expr)
		if suffix != "" {
			b.WriteByte(' ')
			b.WriteString(suffix)
		}
	}
}

// cursorSort rejects sorts whose transformed values cannot be recovered from a model row.
func (q Query[T]) cursorSort() Query[T] {
	if q.order == "" {
		return q
	}
	for item := range orderTerms(q.order) {
		col, suffix, _ := strings.Cut(item, " ")
		if !validIdentifier(col) || suffix != "" && suffix != "DESC" {
			q.err = errors.New("cursor requires simple mapped column ordering")
			return q
		}
	}
	return q
}

// coalesceColumns accepts a pair of names without admitting an arbitrary SQL argument list.
func coalesceColumns(expr string) (string, string, bool) {
	inner, ok := strings.CutPrefix(expr, "COALESCE(")
	if !ok || !strings.HasSuffix(inner, ")") {
		return "", "", false
	}
	return strings.Cut(inner[:len(inner)-1], ",")
}

// orderTerms keeps the comma between fallback columns inside its sort key.
func orderTerms(text string) iter.Seq[string] {
	return func(yield func(string) bool) {
		start, depth := 0, 0
		for i, c := range text {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					if !yield(text[start:i]) {
						return
					}
					start = i + 1
				}
			}
		}
		yield(text[start:])
	}
}

// SelectAs projects a mapped expression into a new field of a ProjectWith report.
// COALESCE(column,?) accepts a single bound fallback value. Other expressions take no values.
func (q Query[T]) SelectAs(expression, field string, values ...any) Calculation[T] {
	args := cloneArgs(values)
	return Calculation[T]{field: field, compile: func(_ context.Context, d DB, m *Model[T], preceding []any) (string, []any, error) {
		if len(args) == 0 && mappedScalar(expression, m.Columns) {
			var b strings.Builder
			d.writeScalar(&b, expression)
			return b.String(), preceding, nil
		}
		col, placeholder, ok := coalesceColumns(expression)
		if !ok || placeholder != "?" || len(args) != 1 || !slices.Contains(m.Columns, col) || len(preceding) >= d.budget() {
			return "", nil, fmt.Errorf("unsupported projection %q", expression)
		}
		quoted, err := d.quote(col)
		if err != nil {
			return "", nil, err
		}
		return "COALESCE(" + quoted + "," + d.param(len(preceding)+1) + ")", append(preceding, args[0]), nil
	}}
}
