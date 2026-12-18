package orm

import "strings"

// writeConsoleSQL highlights common SQL tokens only in terminal output.
// Token boundaries affect styling alone. Preserve every character except controls.
func writeConsoleSQL(line *strings.Builder, text string) {
	const (
		white     = "\033[97m"
		keyword   = "\033[95m"
		function  = "\033[96m"
		parameter = "\033[94m"
		literal   = "\033[92m"
		comment   = "\033[90m"
	)
	current := ""
	for len(text) > 0 {
		n, color := 1, white
		c := text[0]
		switch {
		case strings.HasPrefix(text, "--"):
			color = comment
			n = strings.IndexAny(text, "\r\n")
			if n < 0 {
				n = len(text)
			}
		case strings.HasPrefix(text, "/*"):
			color = comment
			end := strings.Index(text[2:], "*/")
			if end < 0 {
				n = len(text)
			} else {
				n = end + 4
			}
		case c == '\'' || c == '"' || c == '`':
			if c == '\'' {
				color = literal
			}
			for n < len(text) {
				n++
				if text[n-1] == c {
					if n == len(text) || text[n] != c {
						break
					}
					n++
				}
			}
		case c == '?' || c == '$' && len(text) > 1 && text[1] >= '0' && text[1] <= '9':
			color = parameter
			for n < len(text) && text[n] >= '0' && text[n] <= '9' {
				n++
			}
		case c >= '0' && c <= '9':
			color = literal
			for n < len(text) && text[n] >= '0' && text[n] <= '9' {
				n++
			}
		case sqlWordByte(c):
			for n < len(text) && sqlWordByte(text[n]) {
				n++
			}
			switch strings.ToUpper(text[:n]) {
			case "SELECT", "FROM", "WHERE", "AND", "OR", "NOT", "AS", "IN", "IS", "LIKE", "BETWEEN", "EXISTS",
				"INSERT", "INTO", "VALUES", "UPDATE", "SET", "DELETE", "RETURNING", "ON", "CONFLICT", "DO", "NOTHING",
				"WITH", "DISTINCT", "JOIN", "INNER", "LEFT", "RIGHT", "OUTER", "GROUP", "BY", "ORDER", "ASC", "DESC",
				"LIMIT", "OFFSET", "HAVING", "UNION", "ALL", "CASE", "WHEN", "THEN", "ELSE", "END", "FOR", "OVER", "PARTITION",
				"SAVEPOINT", "ROLLBACK", "TO", "RELEASE":
				color = keyword
			case "NULL", "TRUE", "FALSE":
				color = literal
			default:
				if n < len(text) && text[n] == '(' {
					color = function
				}
			}
		}
		if color != current {
			line.WriteString(color)
			current = color
		}
		line.WriteString(singleLine(text[:n]))
		text = text[n:]
	}
	line.WriteString("\033[0m")
}

// sqlWordByte keeps identifiers intact, including UTF-8 bytes and numeric suffixes.
func sqlWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c >= 128
}
