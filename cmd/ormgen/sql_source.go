package main

import (
	"slices"
	"strings"
)

// identifier removes identifier delimiters after the lexer has folded bare
// PostgreSQL words. A quoted "ID" and a bare id can name different keys.
func (m modelSelection) identifier(token string) string {
	if token == "" {
		return ""
	}
	switch token[0] {
	case '"', '`', '[':
		if len(token) < 2 || token[0] == '"' && m.dialect == "mysql" {
			// MySQL normally interprets double quotes as string delimiters.
			return ""
		}
		quote := token[:1]
		token = token[1 : len(token)-1]
		if quote != "[" {
			token = strings.ReplaceAll(token, quote+quote, quote)
		}
	}
	if m.dialect == "sqlite" {
		return foldSQLName(token)
	}
	return token
}

// sqlName compares a table or alias with the name sqlc resolved.
func (m modelSelection) sqlName(token, name string) bool {
	if m.dialect == "sqlite" {
		name = foldSQLName(name)
	}
	return m.identifier(token) == name
}

// columnName allows MySQL's case-insensitive columns without treating
// distinct table aliases as the same record.
func (m modelSelection) columnName(token, name string) bool {
	if m.dialect == "mysql" {
		return foldSQLName(m.identifier(token)) == foldSQLName(name)
	}
	return m.sqlName(token, name)
}

// modelSelection identifies the columns of one full model or sqlc.embed
// within the expanded result list.
type modelSelection struct {
	dialect  string
	table    string
	columns  []sqlColumn
	offset   int
	required bool
}

// statementStart skips CTE definitions and keeps INSERT ... SELECT distinct
// from a SELECT that supplies the result columns.
func statementStart(tokens []string) int {
	return clauseIndex(tokens, func(t string) bool {
		switch strings.ToUpper(t) {
		case "SELECT", "UPDATE", "INSERT", "DELETE":
			return true
		}
		return false
	})
}

// source checks the alias missing from sqlc's column metadata. A self-join
// gives both records the same table and original column names.
func (m modelSelection) source(tokens []string) (string, bool) {
	start := statementStart(tokens)
	if start < 0 || slices.ContainsFunc(tokens[:start], func(t string) bool { return m.sqlName(t, m.table) }) {
		return "", false
	}
	tokens = tokens[start:]
	if !strings.EqualFold(tokens[0], "select") {
		return m.returningSource(tokens)
	}
	// sqlc describes only the first SELECT. Even EXCEPT and INTERSECT
	// can change a key's type (for example, bigint to double precision).
	var first string
	for i := 0; ; i++ {
		end := clauseIndex(tokens, setOperator)
		if end < 0 {
			end = len(tokens)
		}
		part := tokens[:end]
		source, ok := m.selectSource(part, m.required || i > 0)
		if !ok {
			return "", false
		}
		if i == 0 {
			first = source
		}
		if end == len(tokens) {
			return first, true
		}
		tokens = tokens[nextBranch(tokens, end):]
	}
}

// returningSource proves the write target or an explicitly qualified
// PostgreSQL FROM/USING row. Derived tables can mix two records even when
// sqlc reports the same original table for every returned column.
func (m modelSelection) returningSource(tokens []string) (string, bool) {
	i := clauseIndex(tokens, func(t string) bool { return strings.EqualFold(t, "returning") })
	if i < 2 {
		return "", false
	}
	target := tokens[1:i]
	insert := strings.EqualFold(tokens[0], "insert")
	// SQLite permits INSERT OR REPLACE and UPDATE OR IGNORE.
	if len(target) >= 2 && strings.EqualFold(target[0], "or") {
		target = target[2:]
	}
	if insert || strings.EqualFold(tokens[0], "delete") {
		keyword := "from"
		if insert {
			keyword = "into"
		}
		if len(target) == 0 || !strings.EqualFold(target[0], keyword) {
			return "", false
		}
		target = target[1:]
	}
	list := tokens[i+1:]
	if ref, direct := m.tableRef(target, insert); direct {
		if source, ok := m.columnSource(list, true); ok && (source == "" || m.matches(ref, source)) {
			return source, true
		}
	}
	if m.dialect != "postgres" || insert {
		return "", false
	}
	clause := "from"
	if strings.EqualFold(tokens[0], "delete") {
		clause = "using"
	}
	start := clauseIndex(target, func(t string) bool { return t == clause })
	source, ok := m.columnSource(list, false)
	if start < 0 || !ok || source == "" {
		return "", false
	}
	return source, slices.ContainsFunc(m.directSources(target[start:]), func(ref tableSource) bool {
		return m.matches(ref, source) && !(m.required && ref.optional)
	})
}

// optionalSources supplements sqlc when a whole join group is optional or
// a PostgreSQL write returns columns from an outer join. The result can be
// absent even when every underlying table column is declared NOT NULL.
func (s *sqlStatement) optionalSources(dialect string) {
	tokens := outerSQL(dialect, s.Text)
	start := statementStart(tokens)
	if start < 0 {
		return
	}
	tokens = tokens[start:]
	if i := clauseIndex(tokens, setOperator); i >= 0 {
		tokens = tokens[:i]
	}
	read := strings.EqualFold(tokens[0], "select")
	clause := "from"
	switch {
	case read:
		if !slices.Contains(tokens, "(") {
			return
		}
	case dialect != "postgres" || strings.EqualFold(tokens[0], "insert"):
		return
	case strings.EqualFold(tokens[0], "delete"):
		clause = "using"
	}
	from := clauseIndex(tokens, func(t string) bool { return strings.EqualFold(t, clause) })
	if from < 1 {
		return
	}
	list, sources := selectList(dialect, tokens[1:from]), tokens[from:]
	if !read {
		i := clauseIndex(sources, func(t string) bool { return strings.EqualFold(t, "returning") })
		if i < 0 {
			return
		}
		list, sources = sources[i+1:], sources[:i]
	}
	for i, c := range s.Columns {
		if !c.NotNull || c.Table.Name == "" {
			continue
		}
		m := modelSelection{dialect: dialect, table: c.Table.Name, columns: s.Columns[i : i+1], offset: i}
		refs := m.directSources(sources)
		source, ok := m.columnSource(list, true)
		if !ok {
			continue
		}
		for _, ref := range refs {
			if ref.optional && (m.matches(ref, source) || read && source == "" && len(refs) == 1) {
				s.Columns[i].NotNull = false
				s.adjustedResult = true
			}
		}
	}
}

// qualifiedWord marks the next part of a name such as p.union. The lexer
// keeps decimal points inside numeric tokens.
func qualifiedWord(tokens []string, i int) bool {
	return i > 0 && tokens[i-1] == "."
}

// clauseIndex ignores qualified identifiers such as p.from and p.union.
func clauseIndex(tokens []string, match func(string) bool) int {
	for i, token := range tokens {
		if match(token) && !qualifiedWord(tokens, i) {
			return i
		}
	}
	return -1
}

// setOperator separates outer SELECT lists whose aliases have independent scopes.
func setOperator(token string) bool {
	switch strings.ToUpper(token) {
	case "UNION", "INTERSECT", "EXCEPT":
		return true
	}
	return false
}

// nextBranch skips the set operator and its optional duplicate policy.
func nextBranch(tokens []string, operator int) int {
	i := operator + 1
	if i < len(tokens) && (strings.EqualFold(tokens[i], "all") || strings.EqualFold(tokens[i], "distinct")) {
		i++
	}
	return i
}

// mysqlSelectOption recognizes modifiers before the first result column.
// These affect execution or deduplication without changing column provenance.
func mysqlSelectOption(token string) bool {
	switch strings.ToUpper(token) {
	case "ALL", "DISTINCT", "DISTINCTROW", "HIGH_PRIORITY", "STRAIGHT_JOIN",
		"SQL_SMALL_RESULT", "SQL_BIG_RESULT", "SQL_BUFFER_RESULT", "SQL_CACHE",
		"SQL_NO_CACHE", "SQL_CALC_FOUND_ROWS":
		return true
	}
	return false
}

// selectSource checks that a required key comes from a preserved table.
// sqlc reports only the first SELECT and can miss an optional join group.
func (m modelSelection) selectSource(tokens []string, requirePresent bool) (string, bool) {
	from := clauseIndex(tokens, func(t string) bool { return strings.EqualFold(t, "from") })
	if from < 2 || !strings.EqualFold(tokens[0], "select") || syntheticGroups(tokens[from:]) {
		return "", false
	}
	list := selectList(m.dialect, tokens[1:from])
	refs := m.directSources(tokens[from:])
	source, ok := m.columnSource(list, len(refs) == 1)
	if !ok || len(refs) == 0 {
		return "", false
	}
	if source == "" {
		if len(refs) != 1 || requirePresent && refs[0].optional {
			return "", false
		}
		if !m.sqlName(refs[0].name, m.table) {
			source = refs[0].name
		}
		return source, true
	}
	return source, slices.ContainsFunc(refs, func(ref tableSource) bool {
		return m.matches(ref, source) && !(requirePresent && ref.optional)
	})
}

// selectList skips modifiers that occupy no result column.
func selectList(dialect string, list []string) []string {
	if dialect == "mysql" {
		for len(list) > 1 && list[1] != "." && mysqlSelectOption(list[0]) {
			list = list[1:]
		}
	} else if len(list) > 0 && (strings.EqualFold(list[0], "all") || strings.EqualFold(list[0], "distinct")) {
		list = list[1:]
		if len(list) >= 2 && strings.EqualFold(list[0], "on") && list[1] == "()" {
			list = list[2:]
		}
	}
	return list
}

// syntheticGroups detects subtotals that can replace a stored value with
// NULL while retaining the row's primary key and original column metadata.
func syntheticGroups(tokens []string) bool {
	grouped := false
	for i := 1; i < len(tokens); i++ {
		// PostgreSQL permits p.order as a grouping column before ROLLUP.
		if qualifiedWord(tokens, i) {
			continue
		}
		if !grouped {
			grouped = strings.EqualFold(tokens[i-1], "group") && strings.EqualFold(tokens[i], "by")
			continue
		}
		switch strings.ToUpper(tokens[i]) {
		case "HAVING", "ORDER", "LIMIT", "WINDOW", "FOR":
			return false
		case "ROLLUP", "CUBE":
			if strings.EqualFold(tokens[i-1], "with") || i+1 < len(tokens) && tokens[i+1] == "()" {
				return true
			}
		case "SETS":
			if strings.EqualFold(tokens[i-1], "grouping") {
				return true
			}
		}
	}
	return false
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
		if i > 0 && (!single || qualifier != "" && source != "") && !m.sameAlias(qualifier, source) {
			return "", false
		}
		if qualifier != "" {
			source = qualifier
		}
		if len(list) == 0 || !m.columnName(list[0], col.Original) {
			return "", false
		}
		list = list[1:]
		if len(list) >= 2 && strings.EqualFold(list[0], "as") && m.columnName(list[1], col.Name) {
			list = list[2:]
		} else if len(list) > 0 && m.columnName(list[0], col.Name) {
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
	optional     bool
}

// sameAlias compares simple aliases in either spelling emitted by sqlc.
// Qualified paths cannot be reduced to a quoted name containing a dot.
func (m modelSelection) sameAlias(a, b string) bool {
	if a == b {
		return true
	}
	if a == "" || b == "" || strings.Contains(a, ".") || strings.Contains(b, ".") {
		return false
	}
	return m.identifier(a) != "" && m.identifier(a) == m.identifier(b)
}

// matches requires both the schema and table for qualified paths.
func (m modelSelection) matches(ref tableSource, source string) bool {
	return m.sameAlias(ref.name, source) || ref.schema != "" && source == ref.schema+"."+ref.name
}

// joinKeyword keeps dialect-specific joins distinct from aliases on other engines.
func joinKeyword(dialect, token string) bool {
	return strings.EqualFold(token, "join") || dialect == "mysql" && strings.EqualFold(token, "straight_join")
}

// joinSides identifies the sides that can be absent in a real JOIN clause.
// LEFT(name, 1) and RIGHT(name, 1) in a filter never introduce tables.
func joinSides(tokens []string) (leftOptional, rightOptional bool) {
	if len(tokens) > 0 && strings.EqualFold(tokens[len(tokens)-1], "outer") {
		tokens = tokens[:len(tokens)-1]
	}
	if len(tokens) == 0 || qualifiedWord(tokens, len(tokens)-1) {
		return false, false
	}
	switch strings.ToUpper(tokens[len(tokens)-1]) {
	case "LEFT":
		return false, true
	case "RIGHT":
		return true, false
	case "FULL":
		return true, true
	}
	return false, false
}

// directSources rules out a derived table that has already mixed two records.
func (m modelSelection) directSources(from []string) []tableSource {
	var refs []tableSource
	type scope struct {
		start    int
		optional bool
	}
	var current scope
	var parents []scope
	nextOptional := false
	for i, token := range from {
		if qualifiedWord(from, i) {
			continue
		}
		optional := current.optional
		switch strings.ToUpper(token) {
		case "WHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "WINDOW", "FOR":
			return refs
		case "FROM":
		case ",":
			// SQLite evaluates joins from left to right. PostgreSQL and
			// MySQL join the tables after a comma before combining the lists.
			if m.dialect != "sqlite" {
				current.start = len(refs)
			}
		case "(":
			parents = append(parents, current)
			current = scope{len(refs), nextOptional}
			optional = current.optional
		case ")":
			current = parents[len(parents)-1]
			parents = parents[:len(parents)-1]
			continue
		case "USING":
			if i != 0 {
				continue
			}
		default:
			if !joinKeyword(m.dialect, token) {
				continue
			}
			left, right := joinSides(from[:i])
			if left {
				for j := current.start; j < len(refs); j++ {
					refs[j].optional = true
				}
			}
			optional = current.optional || right
		}
		nextOptional = optional
		if ref, ok := m.tableRef(from[i+1:], false); ok {
			ref.optional = optional
			refs = append(refs, ref)
		}
	}
	return refs
}

// tableRef resolves a direct reference to the model's table. An INSERT
// column list specifies the destination and cannot rename the result fields.
func (m modelSelection) tableRef(ref []string, insert bool) (tableSource, bool) {
	if m.dialect == "postgres" && len(ref) > 0 && strings.EqualFold(ref[0], "ONLY") {
		ref = ref[1:]
	}
	var source tableSource
	if len(ref) >= 3 && ref[1] == "." {
		source.schema = ref[0]
		ref = ref[2:]
	}
	if len(ref) == 0 || !m.sqlName(ref[0], m.table) {
		return tableSource{}, false
	}
	source.name = ref[0]
	ref = ref[1:]
	if m.dialect == "mysql" && len(ref) >= 2 && strings.EqualFold(ref[0], "partition") && ref[1] == "()" {
		ref = ref[2:]
	}
	if m.dialect == "postgres" && len(ref) > 0 && ref[0] == "*" {
		ref = ref[1:]
	}
	if len(ref) >= 2 && strings.EqualFold(ref[0], "as") {
		source, ref = tableSource{name: ref[1]}, ref[2:]
	} else if len(ref) > 0 && !endsTableRef(m.dialect, ref[0]) {
		source, ref = tableSource{name: ref[0]}, ref[1:]
	}
	// PostgreSQL permits FROM people AS p(name, id). The names can
	// switch columns by position without changing sqlc's metadata.
	if !insert && len(ref) > 0 && ref[0] == "()" {
		return tableSource{}, false
	}
	return source, true
}

// endsTableRef separates an implicit alias from a join, clause or table modifier.
func endsTableRef(dialect, token string) bool {
	switch strings.ToUpper(token) {
	case "SET", "VALUES", "DEFAULT", "OVERRIDING", "SELECT",
		"TABLESAMPLE", "*", "USE", "IGNORE", "FORCE", "INDEXED", "NOT",
		"LEFT", "RIGHT", "FULL", "CROSS", "INNER", "NATURAL", "ON", "USING",
		"WHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "WINDOW", "FOR", ",", "()", ")":
		return true
	}
	return joinKeyword(dialect, token)
}
