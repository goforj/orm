package main

import (
	"slices"
	"strings"
	"testing"
)

// TestSQLTokens checks where the outer SELECT resumes after a literal or a
// comment. A hidden set operator would let a second record pass as a model.
func TestSQLTokens(t *testing.T) {
	if got := outerSQL("postgres", "1_000. UNION SELECT 1.25, p.union(2)"); !slices.Equal(got, []string{"1_000.", "union", "select", "1.25", ",", "p", ".", "union", "()"}) {
		t.Fatalf("decimal or qualified identifier changed the outer clauses: %v", got)
	}
	if got := outerSQL("postgres", "SELECT COUNT(*) FROM people WHERE id = lastval()"); !slices.Equal(got, []string{"select", "count", "()", "from", "people", "where", "id", "=", "lastval", "()"}) {
		t.Fatalf("nested expressions escaped the outer result list: %v", got)
	}
	for _, tc := range []struct{ dialect, inner string }{
		{"postgres", "$body$ UNION ( ' /* $other$ $body$"},
		{"postgres", "$$)$$"},
		{"postgres", "e'a\\'('"},
		{"postgres", "/* outer /* hidden */ UNION ) */ $1"},
		{"postgres", "'ordinary '' ('"},
		{"postgres", "'end with backslash\\'"},
		{"mysql", "'a\\'b'"},
		{"mysql", "\"a\\\"b\""},
		{"mysql", "'/*M! UNION */'"},
		{"mysql", "'/*! UNION */'"},
		{"mysql", "1 -- comment (\r\n"},
		{"sqlite", "'backslash\\'"},
		{"sqlite", "[quoted ( column]"},
	} {
		input := "SELECT id FROM people WHERE id=" + tc.inner + " UNION ALL (SELECT id FROM people)"
		tokens := outerSQL(tc.dialect, input)
		if len(tokens) < 6 || !slices.EqualFunc(tokens[len(tokens)-6:], []string{"union", "all", "select", "id", "from", "people"}, strings.EqualFold) {
			t.Errorf("%s lost the second branch in %s: %v", tc.dialect, input, tokens)
		}
	}
}

// TestSQLTokenFailures requires a complete source trace even for a malformed
// statement supplied as metadata or a conditional statement the server executes.
func TestSQLTokenFailures(t *testing.T) {
	for _, tc := range []struct{ dialect, tail string }{
		{"postgres", "WHERE name=$tag$missing end"},
		{"postgres", "WHERE name=E'unterminated"},
		{"postgres", "/* /* nested */"},
		{"postgres", "UNION ALL (SELECT id FROM people"},
		{"mysql", "/*!80000 UNION SELECT id FROM people */"},
		{"mysql", "/*M! UNION SELECT id FROM people */"},
		{"mysql", "WHERE name='unfinished\\"},
		{"sqlite", "WHERE [missing = 1"},
	} {
		if got := outerSQL(tc.dialect, "SELECT id FROM people "+tc.tail); got != nil {
			t.Errorf("%s accepted %s as %v", tc.dialect, tc.tail, got)
		}
	}
}

// TestSQLCommand keeps ordinary comments from changing execution timing.
func TestSQLCommand(t *testing.T) {
	for _, tc := range []struct{ dialect, text, cmd, want string }{
		{"postgres", "/* first /* inner */ end */ SELECT id FROM people", ":many", "Browse() PersonBrowseQuery"},
		{"sqlite", "-- a SELECT\n WITH ids AS (SELECT id FROM people) SELECT id FROM ids", ":many", "Browse(ctx context.Context)"},
		{"mysql", "# a SELECT\nDELETE FROM people", ":exec", "Browse(ctx context.Context) error"},
		{"mysql", "/*! DELETE */ SELECT id FROM people", ":many", "cannot determine the SQL command"},
		{"sqlite", "-- only a comment", ":many", "empty SQL statement"},
	} {
		s := sqlStatement{Name: "Browse", Cmd: tc.cmd, Text: tc.text}
		if tc.cmd == ":many" {
			c := sqlColumn{Name: "id", Original: "id", NotNull: true}
			c.Type.Name = "bigint"
			s.Columns = []sqlColumn{c}
		}
		var out sqlMethods
		err := s.render(&out, model{Name: "Person", SQL: "people"}, "people.sql", tc.dialect, nil)
		got := out.String()
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: want %s, got %s", tc.dialect, tc.want, got)
		}
	}
}
