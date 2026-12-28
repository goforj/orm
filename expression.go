package orm

import (
	"context"
	"errors"
	"fmt"
	"iter"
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

// scalarName keeps the original column name when a report transforms its value.
func scalarName(expr string) string {
	if first, _, ok := coalesceColumns(expr); ok {
		return first
	}
	name, _ := scalarColumn(expr, 0)
	return name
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

// expressionWhere compiles normalized operands only after validating their mapped leaves.
func expressionWhere[T any](q Query[T], c Condition[T]) Query[T] {
	left, op, args := c.left, c.op, c.args
	if !mappedScalar(left, q.model.Columns) {
		q.err = errColumn
		return q
	}
	list := op == "IN ?" || op == "NOT IN ?"
	var rhs string
	if list {
		if len(args) == 0 {
			if op == "NOT IN ?" {
				return q
			}
			return addFilter(q, predicate{op: "empty"})
		}
	} else if len(args) == 1 {
		// Split before the operand so compound operators such as NOT LIKE stay intact.
		pos := strings.LastIndexByte(op, ' ')
		op, rhs = op[:pos], op[pos+1:]
	}
	return addFilter(q, predicate{compile: func(_ context.Context, d DB, b *strings.Builder, preceding []any) ([]any, error) {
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
			b.WriteString(d.filterOperator(op))
		}
		if len(preceding) == 0 {
			return slices.Clip(args), nil
		}
		return append(preceding, args...), nil
	}})
}

// whereColumn compares two distinct mapped scalar expressions without interpreting values as SQL.
// Identical operands are rejected so a self-comparison cannot authorize an unrestricted write.
func whereColumn[T any](q Query[T], left, operator, right string) Query[T] {
	if q.model.transformed(left) || q.model.transformed(right) {
		q.err = errStoredExpression
		return q
	}
	if q.model == nil || left == right || !mappedScalar(left, q.model.Columns) || !mappedScalar(right, q.model.Columns) {
		q.err = errors.New("expected mapped comparison operands")
		return q
	}
	return addFilter(q, predicate{compile: func(_ context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		d.writeScalar(b, left)
		b.WriteByte(' ')
		b.WriteString(operator)
		b.WriteByte(' ')
		d.writeScalar(b, right)
		return args, nil
	}})
}

// sortQuery validates each expression before retaining the immutable order description.
func sortQuery[T any](q Query[T], col string, desc bool) Query[T] {
	if q.model == nil {
		q.err = errors.New("unknown sort key")
		return q
	}
	if q.model.transformed(col) {
		q.err = errStoredExpression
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
	q.err = errors.New("unknown sort key")
	return q
}

// writeOrder renders validated sorts and emulates explicit null placement on MySQL.
func writeOrder(b *strings.Builder, d DB, order string) {
	if validIdentifier(order) {
		_ = d.writeIdentifier(b, order)
		return
	}
	if order == "" {
		return
	}
	first := true
	for item := range orderTerms(order) {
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
func cursorSort[T any](q Query[T]) Query[T] {
	if q.order == "" {
		return q
	}
	for item := range orderTerms(q.order) {
		col, _, _ := strings.Cut(item, " ")
		if !validIdentifier(col) {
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

// selectAs projects a mapped expression into a new field of a ProjectWith report.
// COALESCE accepts one bound fallback for a validated scalar expression.
func (source *Model[T]) selectAs(expression, field string, values ...any) Calculation[T] {
	args := cloneArgs(values)
	return Calculation[T]{field: field, storageColumn: expression, allowMapped: true, compile: func(_ context.Context, d DB, m *Model[T], preceding []any) (string, []any, error) {
		if source == nil || source != m {
			return "", nil, errColumn
		}
		if !validIdentifier(expression) && m.transformed(expression) {
			return "", nil, errStoredExpression
		}
		if len(args) == 0 && mappedScalar(expression, m.Columns) {
			var b strings.Builder
			d.writeScalar(&b, expression)
			return b.String(), preceding, nil
		}
		col, placeholder, ok := coalesceColumns(expression)
		if !ok || placeholder != "?" || len(args) != 1 || !mappedScalar(col, m.Columns) || len(preceding) >= d.budget() {
			return "", nil, fmt.Errorf("unsupported projection %q", expression)
		}
		var b strings.Builder
		b.WriteString("COALESCE(")
		d.writeScalar(&b, col)
		b.WriteByte(',')
		d.writeParam(&b, len(preceding)+1)
		b.WriteByte(')')
		return b.String(), append(preceding, args[0]), nil
	}}
}
