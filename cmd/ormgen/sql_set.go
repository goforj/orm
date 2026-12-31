package main

import (
	"fmt"
	"slices"
	"strings"
)

// setBranch keeps the SELECT list separate from filters and ordering. Only
// UNION can add rows missing from the first result.
type setBranch struct {
	query string
	items []setItem
	union bool
}

// setBranches extracts the result-producing clauses from sqlc's expanded SQL.
// Dropping filters also avoids gaps in numbered parameters when a later
// branch uses $2 and the first branch alone binds $1.
func (s sqlStatement) setBranches(dialect string) ([]setBranch, error) {
	text := s.Text
	tokens, ends := outerSQLPositions(dialect, text)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("cannot trace the SQL result. Use explicit SELECT statements outside executable comments")
	}
	if err := s.checkNestedSet(dialect, tokens); err != nil {
		return nil, err
	}
	if clauseIndex(tokens, setOperator) < 0 {
		return nil, nil
	}
	start := statementStart(tokens)
	if start < 0 || !strings.EqualFold(tokens[start], "select") {
		return nil, nil
	}
	prefix := text[:ends[start]-len("select")]
	var branches []setBranch
	union := true
	for {
		if start >= len(tokens) || !strings.EqualFold(tokens[start], "select") {
			return nil, fmt.Errorf("cannot verify set branch %d. Use a SELECT with explicit columns", len(branches)+1)
		}
		next := clauseIndex(tokens[start:], setOperator)
		end := len(tokens)
		if next >= 0 {
			end = start + next
		}
		part := tokens[start:end]
		if syntheticGroups(part) {
			return nil, fmt.Errorf("cannot verify subtotals in set branch %d. Select explicit nullable columns from a subquery", len(branches)+1)
		}
		stop := clauseIndex(part, func(t string) bool {
			switch strings.ToUpper(t) {
			case "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "WINDOW", "FOR", ";":
				return true
			}
			return false
		})
		if stop >= 0 {
			part = part[:stop]
		}
		list, _ := resultParts(dialect, part)
		branches = append(branches, setBranch{
			query: prefix + probeSelect(text, part, ends[start:start+len(part)]),
			items: setItems(list),
			union: union,
		})
		if next < 0 {
			return branches, nil
		}
		union = strings.EqualFold(tokens[end], "union")
		start = nextBranch(tokens, end)
	}
}

// checkNestedSet keeps a nested set usable as a filter. When it supplies
// the result, sqlc exposes only its first branch, including for a CTE.
func (s sqlStatement) checkNestedSet(dialect string, tokens []string) error {
	if !slices.Contains(tokens, nestedSetGroup) {
		return nil
	}
	if end := clauseIndex(tokens, setOperator); end >= 0 {
		tokens = tokens[:end]
	}
	if where := clauseIndex(tokens, func(t string) bool { return strings.EqualFold(t, "where") }); where >= 0 {
		tokens = tokens[:where]
	}
	if !slices.Contains(tokens, nestedSetGroup) {
		return nil
	}
	list, _ := resultParts(dialect, tokens)
	items := setItems(list)
	offset := 0
	for i, c := range s.Columns {
		if c.Embed.Name != "" {
			offset += len(c.Expanded)
			continue
		}
		// An expression such as x.id + 0 loses its table in sqlc's output.
		// Only an independently required value can bypass the source check.
		verified := offset < len(items) && items[offset] == requiredValue
		if !verified && c.Table.Name != "" {
			m := modelSelection{dialect: dialect, table: c.Table.Name, columns: s.Columns[i : i+1], offset: offset}
			_, verified = m.source(tokens)
		}
		if !verified {
			return fmt.Errorf("cannot verify %s through a nested set operation. Move the UNION, INTERSECT or EXCEPT to the outer SELECT, or use WHERE EXISTS for filtering", c.Name)
		}
		offset++
	}
	return nil
}

// probeSelect removes redundant parentheses around a standalone NULL in a
// probe. sqlc's SQLite analyzer treats (NULL) as a column named "(null)".
func probeSelect(text string, tokens []string, ends []int) string {
	start := ends[0] - len("select")
	var query strings.Builder
	for i, token := range tokens {
		if token != nullGroup || i == 0 {
			continue
		}
		switch strings.ToUpper(tokens[i-1]) {
		case "SELECT", "DISTINCT", "ALL", ",":
			query.WriteString(text[start:ends[i-1]])
			query.WriteString(" NULL")
			start = ends[i]
		}
	}
	query.WriteString(text[start:ends[len(ends)-1]])
	return query.String()
}

// setItem records what an expression proves independently of sqlc. In
// particular, MySQL describes a bare NULL as required text in any column.
type setItem uint8

const (
	directColumn setItem = iota
	requiredValue
	nullableExpression
	literalNull
	uncastNullIf
)

// nullable marks expressions that can override a required type from sqlc.
func (item setItem) nullable() bool {
	return item != directColumn && item != requiredValue
}

// setItems splits only outer commas, preserving sqlc's physical column order.
func setItems(list []string) []setItem {
	var items []setItem
	for _, expr := range sqlExpressions(list) {
		items = append(items, setExpression(expr))
	}
	return items
}

// withoutAlias leaves the expression intact when its final identifier is
// a qualified column or window name.
func withoutAlias(expr []string) []string {
	n := len(expr)
	if n >= 3 && strings.EqualFold(expr[n-2], "as") {
		return expr[:n-2]
	}
	if n >= 2 && expr[n-2] != "." && !strings.EqualFold(expr[n-2], "over") && (sqlWord.MatchString(expr[n-1]) || strings.ContainsAny(expr[n-1][:1], "`\"[")) {
		return expr[:n-1]
	}
	return expr
}

// setExpression limits required fields to direct references, literals and
// known non-null expressions. sqlc can report 1 + NULL as a required integer.
func setExpression(expr []string) setItem {
	expr = withoutAlias(expr)
	qualifier := ""
	for len(expr) >= 3 && expr[1] == "." {
		qualifier = expr[0]
		expr = expr[2:]
	}
	if qualifier == "" && (nonNullLiteral(expr) || countExpression(expr) || len(expr) == 2 && expr[1] == fallbackGroup) {
		return requiredValue
	}
	if bareNullIf(expr) {
		return uncastNullIf
	}
	if len(expr) != 1 || expr[0] == "()" || expr[0] == nestedSetGroup || strings.HasPrefix(expr[0], wrappedNullIf) || expr[0] == "?" {
		return nullableExpression
	}
	if qualifier == "" && (strings.EqualFold(expr[0], "null") || expr[0] == nullGroup) {
		return literalNull
	}
	return directColumn
}

// countExpression accepts modifiers that change which rows COUNT sees.
// Arithmetic outside the aggregate can still turn its result into NULL.
func countExpression(expr []string) bool {
	if len(expr) < 2 || !strings.EqualFold(expr[0], "count") || !strings.HasPrefix(expr[1], "(") {
		return false
	}
	tail := expr[2:]
	if len(tail) >= 2 && strings.EqualFold(tail[0], "filter") && strings.HasPrefix(tail[1], "(") {
		tail = tail[2:]
	}
	return len(tail) == 0 || len(tail) == 2 && strings.EqualFold(tail[0], "over")
}

// resolveSet asks sqlc about the remaining branches in a single invocation.
// The original statement and parameter metadata are the only ones used at runtime.
func (s *sqlStatement) resolveSet(dialect, schema, name string, models []model) error {
	branches, err := s.setBranches(dialect)
	if err != nil || len(branches) == 0 {
		return err
	}
	var probes strings.Builder
	for i, branch := range branches[1:] {
		fmt.Fprintf(&probes, "-- name: Branch%08d :many\n%s;\n", i+2, branch.query)
	}
	later, err := compileSQL(dialect, schema, name, []byte(probes.String()))
	if err != nil {
		return fmt.Errorf("cannot verify set result columns. Select explicit columns with compatible casts: %w", err)
	}
	for i := range later {
		if err := later[i].checkNestedSet(dialect, outerSQL(dialect, later[i].Text)); err != nil {
			return fmt.Errorf("set branch %d: %w", i+2, err)
		}
		if err := later[i].resolveProjection(dialect); err != nil {
			return fmt.Errorf("set branch %d: %w", i+2, err)
		}
	}
	return s.mergeSet(branches, later, models)
}

// mergeSet matches physical columns by position. An embed occupies one Go
// field but spans several SQL columns already verified by modelSelection.
func (s *sqlStatement) mergeSet(branches []setBranch, later []sqlStatement, models []model) error {
	var columns []*sqlColumn
	for i := range s.Columns {
		c := &s.Columns[i]
		if c.Embed.Name != "" {
			columns = append(columns, make([]*sqlColumn, len(c.Expanded))...)
		} else {
			columns = append(columns, c)
		}
	}
	if len(later) != len(branches)-1 {
		return fmt.Errorf("inconsistent set branch count")
	}
	for i, branch := range branches {
		if len(branch.items) != len(columns) || i > 0 && len(later[i-1].Columns) != len(columns) {
			return fmt.Errorf("set branch %d has a different result width. List each column explicitly", i+1)
		}
	}
	for j, c := range columns {
		if c == nil {
			continue
		}
		first := branches[0].items[j]
		unknown := first == literalNull
		required := c.NotNull && !first.nullable()
		for i, stmt := range later {
			branch := branches[i+1]
			item, other := branch.items[j], stmt.Columns[j]
			if branch.union && (item.nullable() || !other.NotNull) {
				required = false
			}
			if item == literalNull {
				continue
			}
			if unknown {
				other.Name = c.Name
				*c = other
				unknown = false
				s.adjustedResult = true
			}
			if err := c.compatibleSetColumn(other, models); err != nil {
				return fmt.Errorf("set branch %d, column %d (%s): %w", i+2, j+1, c.Name, err)
			}
		}
		if unknown {
			return fmt.Errorf("cannot infer a type from NULL in every set branch for %s. Cast a NULL to the intended type", c.Name)
		}
		if c.NotNull != required {
			c.NotNull = required
			s.adjustedResult = true
		}
	}
	return nil
}

// compatibleSetColumn checks scan types independently of branch-local aliases and nullability.
func (c sqlColumn) compatibleSetColumn(other sqlColumn, models []model) error {
	owner, field := c.storedField(models)
	nextOwner, nextField := other.storedField(models)
	if owner != "" || nextOwner != "" {
		if owner != nextOwner || field.SQL != nextField.SQL {
			return fmt.Errorf("select the same stored field in every set branch")
		}
		return nil
	}
	c.NotNull, other.NotNull = true, true
	left, err := c.scalar()
	if err != nil {
		return err
	}
	right, err := other.scalar()
	if err != nil {
		return err
	}
	if left != right {
		return fmt.Errorf("incompatible result types %s and %s. Cast the columns to a common type", left, right)
	}
	return nil
}
