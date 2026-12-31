package main

import (
	"iter"
	"regexp"
	"slices"
	"strings"
)

var (
	sqlWord   = regexp.MustCompile(`^[\pL_][\pL\pN_$]*`)
	decimal   = regexp.MustCompile(`^[0-9][0-9_]*(\.[0-9_]*)?`)
	dollarTag = regexp.MustCompile(`^\$([\pL_][\pL\pN_]*)?\$`)
)

// sqlLexer reads sqlc's expanded SQL without rewriting the statement sent to
// the driver. Both dispatch and row identity must agree on what is executable.
type sqlLexer struct {
	dialect, text string
}

// next skips ordinary comments and keeps quoted text opaque. An empty token
// means end of input. A false result means the statement cannot be traced.
func (l *sqlLexer) next() (string, bool) {
	mysql, postgres := l.dialect == "mysql", l.dialect == "postgres"
	for {
		s := strings.TrimLeft(l.text, " \r\n\t\v\f")
		if s == "" {
			return "", true
		}
		switch {
		case strings.HasPrefix(s, "--") && (!mysql || len(s) == 2 || s[2] <= ' '), mysql && s[0] == '#':
			end := strings.IndexAny(s, "\r\n")
			if end < 0 {
				return "", true
			}
			l.text = s[end:]
			continue
		case strings.HasPrefix(s, "/*"):
			// MySQL and MariaDB can execute these comments conditionally. The
			// server version and the resulting SELECT branches are unknown.
			if mysql && (strings.HasPrefix(s, "/*!") || strings.HasPrefix(s, "/*M!")) {
				return "", false
			}
			end := sqlCommentEnd(s, postgres)
			if end == 0 {
				return "", false
			}
			l.text = s[end:]
			continue
		}
		end := 1
		switch {
		case s[0] >= '0' && s[0] <= '9':
			// In 1_000. UNION the period belongs to the number. Leaving it
			// separate would hide an entire result branch as a qualified name.
			end = len(decimal.FindString(s))
		case postgres && (strings.HasPrefix(s, "E'") || strings.HasPrefix(s, "e'")):
			s = s[1:]
			end = sqlQuoteEnd(s, true)
		case s[0] == '\'' || s[0] == '"' || s[0] == '`' || s[0] == '[' && l.dialect == "sqlite":
			end = sqlQuoteEnd(s, mysql && s[0] != '`')
		case postgres && s[0] == '$':
			if tag := dollarTag.FindString(s); tag != "" {
				i := strings.Index(s[len(tag):], tag)
				if i < 0 {
					return "", false
				}
				end = 2*len(tag) + i
			}
		default:
			if word := sqlWord.FindString(s); word != "" {
				l.text = s[len(word):]
				if !mysql {
					word = foldSQLName(word)
				}
				return word, true
			}
		}
		if end == 0 {
			return "", false
		}
		l.text = s[end:]
		return s[:end], true
	}
}

// foldSQLName folds unquoted ASCII identifiers while preserving distinct
// Unicode identifiers and the spelling of case-sensitive MySQL aliases.
func foldSQLName(name string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, name)
}

// sqlQuoteEnd handles doubled delimiters and dialects with backslash escapes.
func sqlQuoteEnd(s string, escapes bool) int {
	quote := s[0]
	if quote == '[' {
		quote = ']'
	}
	for i := 1; i < len(s); i++ {
		switch {
		case escapes && s[i] == '\\':
			i++
		case s[i] == quote:
			if quote != ']' && i+1 < len(s) && s[i+1] == quote {
				i++
				continue
			}
			return i + 1
		}
	}
	return 0
}

// sqlCommentEnd allows nested block comments only on PostgreSQL.
func sqlCommentEnd(s string, nested bool) int {
	depth := 1
	for i := 2; i+1 < len(s); i++ {
		switch {
		case nested && s[i:i+2] == "/*":
			depth++
			i++
		case s[i:i+2] == "*/":
			depth--
			if depth == 0 {
				return i + 2
			}
			i++
		}
	}
	return 0
}

// outerSQL keeps every result branch visible, including a parenthesized
// UNION operand. Subqueries, expressions and CTE bodies each occupy one token.
func outerSQL(dialect, text string) []string {
	tokens, _ := outerSQLPositions(dialect, text)
	return tokens
}

// outerSQLPositions retains byte boundaries so sqlc can analyze a branch
// verbatim, including its quoted names, expressions and nested subqueries.
func outerSQLPositions(dialect, text string) ([]string, []int) {
	lexer := sqlLexer{dialect, text}
	var tokens []string
	type group struct{ start, open int }
	var groups []group
	var ends []int
	for {
		token, ok := lexer.next()
		if !ok {
			return nil, nil
		}
		end := len(text) - len(lexer.text)
		switch token {
		case "":
			if len(groups) != 0 {
				return nil, nil
			}
			return tokens, ends
		case "(":
			groups = append(groups, group{len(tokens), end})
			continue
		case ")":
			if len(groups) == 0 {
				return nil, nil
			}
			start, open := groups[len(groups)-1].start, groups[len(groups)-1].open
			groups = groups[:len(groups)-1]
			prefix := tokens[:start]
			if startsSetBranch(prefix) {
				continue
			}
			if lexer.visibleRelation(prefix, tokens[start:]) {
				if strings.EqualFold(prefix[start-1], "only") {
					ends[len(ends)-1] = end
					continue
				}
				// A JOIN can make a whole group optional. Keep the boundary
				// so an unrelated table after it keeps its own nullability.
				tokens = slices.Insert(tokens, start, "(")
				ends = slices.Insert(ends, start, open)
				break
			}
			token = expressionGroup(prefix, tokens[start:])
			tokens, ends = prefix, ends[:start]
		}
		tokens = append(tokens, token)
		ends = append(ends, end)
	}
}

// Collapsed expression groups keep the outer SELECT list aligned with sqlc.
const (
	nullGroup      = "(NULL)"
	nullIfGroup    = "(nullif)"
	wrappedNullIf  = "(nullable)"
	fallbackGroup  = "(fallback)"
	nestedSetGroup = "(set)"
)

// expressionGroup preserves result facts before the lexer collapses
// parentheses. An entire COALESCE argument must be a non-NULL literal.
func expressionGroup(prefix, group []string) string {
	if slices.Contains(group, nestedSetGroup) || clauseIndex(group, setOperator) >= 0 {
		return nestedSetGroup
	}
	if len(group) == 1 && (strings.EqualFold(group[0], "null") || group[0] == nullGroup) {
		return nullGroup
	}
	if len(prefix) > 0 && strings.EqualFold(prefix[len(prefix)-1], "coalesce") {
		for _, arg := range sqlExpressions(group) {
			if nonNullLiteral(arg) {
				return fallbackGroup
			}
		}
	}
	if len(prefix) > 0 && strings.EqualFold(prefix[len(prefix)-1], "nullif") || bareNullIf(group) {
		return nullIfGroup
	}
	if containsNullIf(group) {
		// SQLite's analyzer loses the explicit cast type in (CAST(...)).
		// Carry it through grouping, but never through an enclosing function.
		n := len(group)
		if n == 1 || n == 2 && strings.EqualFold(group[0], "cast") {
			return group[n-1]
		}
		if n >= 3 && len(prefix) > 0 && strings.EqualFold(prefix[len(prefix)-1], "cast") && strings.EqualFold(group[n-2], "as") {
			switch typ := strings.ToLower(group[n-1]); typ {
			case "text", "integer", "real", "blob":
				return wrappedNullIf + typ
			}
		}
		return wrappedNullIf
	}
	return "()"
}

// bareNullIf keeps extra parentheses transparent for NULLIF itself. A
// surrounding expression such as CAST or ::text supplies its own type.
func bareNullIf(expr []string) bool {
	return len(expr) == 1 && expr[0] == nullIfGroup ||
		len(expr) == 2 && strings.EqualFold(expr[0], "nullif") && expr[1] == nullIfGroup
}

// containsNullIf retains the possibility of NULL even after an explicit cast.
func containsNullIf(expr []string) bool {
	return slices.ContainsFunc(expr, func(token string) bool {
		return token == nullIfGroup || strings.HasPrefix(token, wrappedNullIf)
	})
}

// groupedCastType trusts the declared type only when the entire result is
// a parenthesized cast. LENGTH((CAST(... AS TEXT))) returns an integer.
func groupedCastType(expr []string) string {
	value := withoutAlias(expr)
	if len(value) != 1 {
		return ""
	}
	typ, cast := strings.CutPrefix(value[0], wrappedNullIf)
	if !cast {
		return ""
	}
	return typ
}

// sqlExpressions splits a SELECT list or function arguments after nested
// commas have been hidden by the lexer.
func sqlExpressions(tokens []string) iter.Seq2[int, []string] {
	return func(yield func(int, []string) bool) {
		list := tokens
		for i := 0; len(list) > 0; i++ {
			at := slices.Index(list, ",")
			if at < 0 {
				at = len(list)
			}
			if !yield(i, list[:at]) {
				return
			}
			list = list[min(at+1, len(list)):]
		}
	}
}

// nonNullLiteral excludes arithmetic such as 1 + NULL while accepting a
// negative sentinel such as the -1 in COALESCE(parent_id, -1).
func nonNullLiteral(expr []string) bool {
	if len(expr) == 2 && (expr[0] == "-" || expr[0] == "+") {
		return decimal.MatchString(expr[1])
	}
	return len(expr) == 1 && (strings.HasPrefix(expr[0], "'") || decimal.MatchString(expr[0]) ||
		strings.EqualFold(expr[0], "true") || strings.EqualFold(expr[0], "false"))
}

// visibleRelation keeps unaliased join groups in the enclosing FROM scope.
// A derived SELECT or an alias on the whole group hides its inner names.
// The lexer is copied so looking ahead cannot consume the next clause.
func (l sqlLexer) visibleRelation(prefix, group []string) bool {
	if len(prefix) == 0 || len(group) == 0 {
		return false
	}
	prev := prefix[len(prefix)-1]
	switch {
	case strings.EqualFold(prev, "only"):
		return l.dialect == "postgres" && (len(group) == 1 || len(group) == 3 && group[1] == ".")
	case strings.EqualFold(prev, "from") || joinKeyword(l.dialect, prev):
		switch strings.ToUpper(group[0]) {
		case "SELECT", "WITH", "VALUES", "TABLE":
			return false
		}
		next, ok := l.next()
		return ok && (next == "" || next == ")" || next == ";" || endsTableRef(l.dialect, next) || setOperator(next))
	}
	return false
}

// startsSetBranch distinguishes UNION ALL (SELECT ...) from a nested filter.
func startsSetBranch(tokens []string) bool {
	i := len(tokens) - 1
	if i >= 0 && (strings.EqualFold(tokens[i], "all") || strings.EqualFold(tokens[i], "distinct")) {
		i--
	}
	return i >= 0 && setOperator(tokens[i]) && !qualifiedWord(tokens, i)
}
