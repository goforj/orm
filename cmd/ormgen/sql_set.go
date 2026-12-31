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
func setBranches(dialect, text string) ([]setBranch, error) {
	tokens, ends := outerSQLPositions(dialect, text)
	if len(tokens) == 0 {
		return nil, fmt.Errorf("cannot trace the SQL result. Use explicit SELECT statements outside executable comments")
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
		list := part[1:]
		var sources []string
		if from := clauseIndex(list, func(t string) bool { return strings.EqualFold(t, "from") }); from >= 0 {
			list, sources = list[:from], list[from:]
		}
		list = selectList(dialect, list)
		branches = append(branches, setBranch{
			query: prefix + probeSelect(text, part, ends[start:start+len(part)]),
			items: setItems(dialect, list, sources),
			union: union,
		})
		if next < 0 {
			return branches, nil
		}
		union = strings.EqualFold(tokens[end], "union")
		start = nextBranch(tokens, end)
	}
}

// probeSelect removes redundant parentheses around a standalone NULL in a
// probe. sqlc's SQLite analyzer treats (NULL) as a column named "(null)".
func probeSelect(text string, tokens []string, ends []int) string {
	start := ends[0] - len("select")
	var query strings.Builder
	for i, token := range tokens {
		if token != "(NULL)" || i == 0 {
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

// setItem supplements sqlc's type with the facts it can lose in a set
// operation. MySQL describes a bare NULL as required text in any column.
type setItem struct {
	literalNull, nullable bool
}

// setItems splits only outer commas. Computed expressions such as CAST(NULL
// AS CHAR) can also be reported as required, even without a source column.
func setItems(dialect string, list, sources []string) []setItem {
	var items []setItem
	selection := modelSelection{dialect: dialect}
	var grouped []tableSource
	if slices.Contains(sources, "(") {
		grouped = selection.directSources(sources)
	}
	for len(list) > 0 {
		at := slices.Index(list, ",")
		if at < 0 {
			at = len(list)
		}
		expr := list[:at]
		if len(expr) >= 3 && strings.EqualFold(expr[len(expr)-2], "as") {
			expr = expr[:len(expr)-2]
		}
		item := setItem{}
		if len(expr) > 0 {
			null := strings.EqualFold(expr[0], "null") || expr[0] == "(NULL)"
			item.literalNull = null && (len(expr) == 1 || len(expr) == 2 && sqlWord.MatchString(expr[1]))
			item.nullable = null || slices.Contains(expr, "()") || strings.EqualFold(expr[0], "case")
			for _, ref := range grouped {
				if ref.optional && (len(expr) < 3 || expr[1] != "." || selection.matches(ref, expr[0])) {
					item.nullable = true
				}
			}
		}
		items = append(items, item)
		list = list[min(at+1, len(list)):]
	}
	return items
}

// resolveSet asks sqlc about the remaining branches in a single invocation.
// The original statement and parameter metadata are the only ones used at runtime.
func (s *sqlStatement) resolveSet(dialect, schema, name string, models []model) error {
	branches, err := setBranches(dialect, s.Text)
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
		unknown := first.literalNull
		required := c.NotNull && !first.nullable
		for i, stmt := range later {
			branch := branches[i+1]
			item, other := branch.items[j], stmt.Columns[j]
			if branch.union && (item.nullable || !other.NotNull) {
				required = false
			}
			if item.literalNull {
				continue
			}
			if unknown {
				other.Name = c.Name
				*c = other
				unknown = false
				s.setProjection = true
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
			s.setProjection = true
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
