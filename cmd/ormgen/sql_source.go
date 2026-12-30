package main

import (
	"regexp"
	"slices"
	"strings"
)

// resultToken keeps quoted identifiers distinct and string literals intact.
const resultToken = `/\*.*?\*/|'(?:''|[^'])*'|"(?:""|[^"])*"|\[[^\]]*\]|` +
	"`(?:``|[^`])*`|" + `[\pL_][\pL\pN_$]*|[^[:space:]]`

// MySQL requires whitespace after two dashes. Treating subtraction as a
// comment could otherwise hide a UNION branch from the origin check.
var (
	resultTokens      = regexp.MustCompile(`(?s)--[^\n]*|` + resultToken)
	mysqlResultTokens = regexp.MustCompile(`(?s)(?:--[ \t\r]|#)[^\n]*|` + resultToken)
)

// outerSQL omits nested queries and literals from clause discovery. sqlc has
// already parsed the statement and expanded stars, including qualified stars.
func outerSQL(dialect, text string) []string {
	pattern := resultTokens
	if dialect == "mysql" {
		pattern = mysqlResultTokens
	}
	var tokens []string
	depth := 0
	for _, token := range pattern.FindAllString(text, -1) {
		switch {
		case strings.HasPrefix(token, "--"), strings.HasPrefix(token, "/*"), dialect == "mysql" && token[0] == '#':
			continue
		case token == "(":
			depth++
			continue
		case token == ")":
			if depth == 0 {
				return nil
			}
			depth--
			token = "()"
		}
		if depth == 0 {
			tokens = append(tokens, token)
		}
	}
	if depth != 0 {
		return nil
	}
	return tokens
}

// sqlName matches sqlc's unquoted column or table name without treating a
// quoted identifier as a keyword.
func sqlName(token, name string) bool {
	switch token[0] {
	case '"', '`', '[':
		return len(token) >= 2 && token[1:len(token)-1] == name
	default:
		return strings.EqualFold(token, name)
	}
}

// modelSelection identifies the columns of one full model or sqlc.embed
// within the expanded result list.
type modelSelection struct {
	table   string
	columns []sqlColumn
	offset  int
}

// source checks the alias missing from sqlc's column metadata. A self-join
// gives both records the same table and original column names.
func (m modelSelection) source(tokens []string) (string, bool) {
	start := slices.IndexFunc(tokens, func(t string) bool {
		switch strings.ToUpper(t) {
		case "SELECT", "UPDATE", "INSERT", "DELETE":
			return true
		}
		return false
	})
	if start < 0 || slices.ContainsFunc(tokens[:start], func(t string) bool { return sqlName(t, m.table) }) {
		return "", false
	}
	tokens = tokens[start:]
	if !strings.EqualFold(tokens[0], "select") {
		i := slices.IndexFunc(tokens, func(t string) bool { return strings.EqualFold(t, "returning") })
		if i < 0 {
			return "", false
		}
		return m.columnSource(tokens[i+1:], false)
	}
	// sqlc gives us metadata for the first SELECT only. Check the other
	// branches against that same ordered set of columns before trusting it.
	var first string
	for i := 0; ; i++ {
		end := slices.IndexFunc(tokens, setOperator)
		if end < 0 {
			end = len(tokens)
		}
		part := tokens[:end]
		if i > 0 && slices.ContainsFunc(part, outerJoin) {
			// The other branches' key nullability is absent from sqlc's metadata.
			return "", false
		}
		source, ok := m.selectSource(part)
		if !ok {
			return "", false
		}
		if i == 0 {
			first = source
		}
		if end == len(tokens) {
			return first, true
		}
		tokens = tokens[end+1:]
		if len(tokens) > 0 && (strings.EqualFold(tokens[0], "all") || strings.EqualFold(tokens[0], "distinct")) {
			tokens = tokens[1:]
		}
	}
}

// outerJoin flags a possible missing row in a secondary result list.
func outerJoin(token string) bool {
	switch strings.ToUpper(token) {
	case "LEFT", "RIGHT", "FULL":
		return true
	}
	return false
}

// setOperator separates outer SELECT lists whose aliases have independent scopes.
func setOperator(token string) bool {
	switch strings.ToUpper(token) {
	case "UNION", "INTERSECT", "EXCEPT":
		return true
	}
	return false
}

// selectSource matches an expanded result list to a direct reference to the model table.
func (m modelSelection) selectSource(tokens []string) (string, bool) {
	from := slices.IndexFunc(tokens, func(t string) bool { return strings.EqualFold(t, "from") })
	if from < 2 || !strings.EqualFold(tokens[0], "select") {
		return "", false
	}
	list := tokens[1:from]
	if strings.EqualFold(list[0], "all") || strings.EqualFold(list[0], "distinct") {
		list = list[1:]
		if len(list) >= 2 && strings.EqualFold(list[0], "on") && list[1] == "()" {
			list = list[2:]
		}
	}
	refs := directSources(tokens[from:], m.table)
	source, ok := m.columnSource(list, len(refs) == 1)
	if !ok || len(refs) == 0 {
		return "", false
	}
	if source == "" {
		if len(refs) != 1 {
			return "", false
		}
		if !sqlName(refs[0].name, m.table) {
			source = refs[0].name
		}
		return source, true
	}
	return source, slices.ContainsFunc(refs, func(ref tableSource) bool {
		return ref.matches(source)
	})
}

// columnSource accepts only references to the original columns. Expressions
// such as COALESCE can inherit metadata from just one of their operands.
func (m modelSelection) columnSource(list []string, single bool) (string, bool) {
	// Nested commas have already been removed by outerSQL.
	for range m.offset {
		i := slices.Index(list, ",")
		if i < 0 {
			return "", false
		}
		list = list[i+1:]
	}
	var source string
	for i, col := range m.columns {
		var qualifier string
		if len(list) >= 3 && list[1] == "." {
			qualifier, list = list[0], list[2:]
			if len(list) >= 3 && list[1] == "." {
				qualifier, list = qualifier+"."+list[0], list[2:]
			}
		}
		if i > 0 && qualifier != source && (!single || qualifier != "" && source != "") {
			return "", false
		}
		if qualifier != "" {
			source = qualifier
		}
		if len(list) == 0 || !sqlName(list[0], col.Original) {
			return "", false
		}
		list = list[1:]
		if len(list) >= 2 && strings.EqualFold(list[0], "as") && sqlName(list[1], col.Name) {
			list = list[2:]
		} else if len(list) > 0 && sqlName(list[0], col.Name) {
			list = list[1:]
		}
		if i+1 < len(m.columns) {
			if len(list) == 0 || list[0] != "," {
				return "", false
			}
			list = list[1:]
		}
	}
	return source, len(list) == 0 || list[0] == ","
}

// tableSource keeps a table's optional schema separate from its local name.
type tableSource struct {
	schema, name string
}

// matches accepts an unaliased table with or without its schema. sqlc can
// also expand a quoted alias's star without the surrounding quotes.
func (s tableSource) matches(source string) bool {
	if source == s.name || s.schema != "" && source == s.schema+"."+s.name {
		return true
	}
	return len(s.name) == len(source)+2 && sqlName(s.name, source) && strings.ToLower(source) == source
}

// directSources rules out a derived table that has already mixed two records.
func directSources(from []string, table string) []tableSource {
	var refs []tableSource
	for i, token := range from {
		switch strings.ToUpper(token) {
		case "WHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "WINDOW", "FOR":
			return refs
		case "FROM", "JOIN", ",":
		default:
			continue
		}
		ref := from[i+1:]
		var source tableSource
		if len(ref) >= 3 && ref[1] == "." {
			source.schema = ref[0]
			ref = ref[2:]
		}
		if len(ref) == 0 || !sqlName(ref[0], table) {
			continue
		}
		source.name = ref[0]
		end := 1
		if len(ref) >= 3 && strings.EqualFold(ref[1], "as") {
			source, end = tableSource{name: ref[2]}, 3
		} else if len(ref) >= 2 {
			switch strings.ToUpper(ref[1]) {
			case "JOIN", "LEFT", "RIGHT", "FULL", "CROSS", "INNER", "NATURAL", "ON", "USING", "WHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "WINDOW", "FOR", ",", "()":
			default:
				source, end = tableSource{name: ref[1]}, 2
			}
		}
		// PostgreSQL permits FROM people AS p(name, id). The names can
		// switch columns by position without changing sqlc's metadata.
		if len(ref) > end && ref[end] == "()" {
			continue
		}
		refs = append(refs, source)
	}
	return refs
}
