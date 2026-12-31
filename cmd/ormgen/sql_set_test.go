package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestSetBranches keeps probe SQL independent of filters, branch order and
// text that resembles an operator inside a CTE, literal or qualified name.
func TestSetBranches(t *testing.T) {
	const cte = `WITH p AS (SELECT id FROM people UNION SELECT id FROM jobs) `
	const first = `SELECT p.id, 'UNION ALL' AS "from" FROM p`
	const second = `SELECT q.id, LEFT(q.name, 1) FROM people q`
	query := cte + first + " WHERE id=$1 UNION ALL (/* head */ " + second + " WHERE q.id=$2) ORDER BY id LIMIT 1"
	branches, err := (sqlStatement{Text: query}).setBranches("postgres")
	if err != nil || len(branches) != 2 || branches[0].query != cte+first || branches[1].query != cte+second ||
		len(branches[1].items) != 2 || !branches[1].union {
		t.Fatalf("unexpected branches %v, %v", branches, err)
	}
	for _, query := range []string{
		"SELECT p.union, p.from, p.order FROM people p",
		"INSERT INTO names SELECT name FROM people UNION SELECT name FROM teams RETURNING name",
		"SELECT (SELECT name FROM people UNION SELECT name FROM teams) AS label",
	} {
		if branches, err := (sqlStatement{Text: query}).setBranches("postgres"); err != nil || len(branches) > 0 {
			t.Errorf("unexpected probe for %s: %v, %v", query, branches, err)
		}
	}
	for _, tc := range []struct{ query, want string }{
		{"SELECT id FROM people UNION ALL VALUES (1)", "set branch 2"},
		{"SELECT id FROM people UNION SELECT id FROM people GROUP BY ROLLUP(id)", "subtotals"},
		{"SELECT id FROM people /*! UNION ALL SELECT NULL */", "outside executable comments"},
	} {
		if _, err := (sqlStatement{Text: tc.query}).setBranches("mysql"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: expected %s, got %v", tc.query, tc.want, err)
		}
	}
}

// TestSetProjections checks actual sqlc metadata in both directions. Bare
// NULL has different reported types and nullability on the three analyzers.
func TestSetProjections(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	const label = "SELECT name AS label FROM people"
	const missing = "SELECT NULL AS label FROM people"
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			type projection struct{ query, want string }
			cases := []projection{
				{missing + " UNION ALL " + label, "*string"},
				{label + " UNION " + label + " UNION ALL SELECT (NULL) FROM people", "*string"},
				{label + " UNION ALL SELECT CAST(NULL AS CHAR) FROM people", "*string"},
				{label + " UNION ALL SELECT 'NULL' FROM people", "string"},
				{label + " UNION ALL " + label, "string"},
				{"SELECT COUNT(*) AS label FROM people UNION ALL SELECT COUNT(name) FROM people", "int64"},
				{label + " UNION ALL SELECT COALESCE(name, '') FROM people", "string"},
				{"SELECT id AS label FROM people UNION ALL SELECT COALESCE(id, -1) FROM people", "int64"},
				{"SELECT id AS label FROM people UNION ALL SELECT 1 + NULL FROM people", "*int64"},
				{missing + " UNION ALL SELECT id FROM people", "*int64"},
			}
			if dialect != "mysql" {
				const first = "SELECT id AS label FROM people UNION ALL SELECT "
				cases = append(cases,
					projection{first + "COUNT(*) OVER () FROM people", "int64"},
					projection{first + "COUNT(*) FILTER (WHERE id > 0) FROM people", "int64"},
				)
			}
			for _, tc := range cases {
				data := []byte("-- name: Names :many\n" + tc.query + ";")
				stmts, err := (model{}).analyzeFile(dialect, schema, "names.sql", data, nil)
				if err != nil || len(stmts) != 1 || len(stmts[0].Columns) != 1 {
					t.Fatalf("%s: %v, %v", tc.query, stmts, err)
				}
				col := stmts[0].Columns[0]
				if got, err := col.scalar(); err != nil || got != tc.want || col.Name != "label" {
					t.Errorf("%s: got %s %s, %v, want label %s", tc.query, col.Name, got, err, tc.want)
				}
			}
		})
	}
}

// TestNestedSets distinguishes filtering against a set from selecting a
// column whose type and nullability depend on hidden branches.
func TestNestedSets(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	const inner = "(SELECT id, name FROM people UNION ALL SELECT id, NULL FROM people)"
	const numbers = "(SELECT id FROM people WHERE id=1 UNION ALL SELECT NULL FROM people WHERE id=2)"
	for _, tc := range []struct {
		label, query string
		valid        bool
	}{
		{"derived", "SELECT x.id, x.name AS display_name FROM " + inner + " x", false},
		{"later", "SELECT id, name AS display_name FROM people UNION ALL SELECT x.id,x.name FROM " + inner + " x", false},
		{"cte", "WITH x AS " + inner + " SELECT id, name AS display_name FROM x", false},
		{"calculated", "SELECT x.id + 0 AS value FROM " + numbers + " x", false},
		{"calculated cte", "WITH x AS " + numbers + " SELECT x.id + 0 AS value FROM x", false},
		{"calculated later", "SELECT id AS value FROM people UNION ALL SELECT x.id + 0 FROM " + numbers + " x", false},
		{"filter", "SELECT id, name AS display_name FROM people WHERE EXISTS " + inner, true},
		{"direct", "SELECT p.id, p.name AS display_name FROM people p JOIN " + inner + " x ON x.id=p.id", true},
		{"count", "SELECT COUNT(*) AS total FROM " + inner + " x", true},
		{"filtered count", "SELECT COUNT(*) FILTER (WHERE x.id > 0) AS total FROM " + inner + " x", true},
		{"fixed", "SELECT 1 AS present FROM " + numbers + " x", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			_, err := (model{}).analyzeFile("sqlite", schema, "directory.sql", []byte("-- name: Directory :many\n"+tc.query+";"), nil)
			if tc.valid && err != nil || !tc.valid && (err == nil || !strings.Contains(err.Error(), "through a nested set operation")) {
				t.Fatalf("valid=%v for %s, got %v", tc.valid, tc.query, err)
			}
		})
	}
}

// TestSetExpressions separates a literal fallback from another calculation
// containing a literal that can still evaluate to NULL.
func TestSetExpressions(t *testing.T) {
	for _, tc := range []struct {
		expr              string
		nullable, literal bool
	}{
		{"NULL missing", true, true},
		{`(NULL) AS "Name"`, true, true},
		{"NULL IS NOT NULL AS known", true, false},
		{"CAST(NULL AS CHAR)", true, false},
		{"id / 0", true, false},
		{"COUNT(NULL) AS n", false, false},
		{"COUNT(*) OVER () AS n", false, false},
		{"COUNT(*) OVER w", false, false},
		{"COUNT(*) FILTER (WHERE id > 0) OVER () n", false, false},
		{"COUNT(*) FILTER (WHERE id > 0) + NULL AS n", true, false},
		{"COUNT(*) OVER () + NULL AS n", true, false},
		{"COUNT(*) + NULL AS n", true, false},
		{"COALESCE(a.name, '') label", false, false},
		{"COALESCE(a.id, 0)", false, false},
		{"COALESCE(a.id, -1)", false, false},
		{"COALESCE(a.id, +1)", false, false},
		{"COALESCE(a.id, -1 + NULL)", true, false},
		{"COALESCE(a.enabled, false)", false, false},
		{"COALESCE(a.id, 1 + NULL)", true, false},
		{"COALESCE(a.id, NULL)", true, false},
		{"p.id AS first", false, false},
		{`"p"."id" "first"`, false, false},
		{"?", true, false},
	} {
		item := setExpression(outerSQL("sqlite", tc.expr))
		if item.nullable() != tc.nullable || (item == literalNull) != tc.literal {
			t.Errorf("%s: got %+v", tc.expr, item)
		}
	}
}

// TestSetDestinations covers the physical offset after an embedded record
// and rejects unverified types before generation can overwrite a working app.
func TestSetDestinations(t *testing.T) {
	id := sqlColumn{Name: "id", NotNull: true}
	id.Type.Name = "integer"
	name := sqlColumn{Name: "name", NotNull: true}
	name.Type.Name = "text"
	embed := sqlColumn{Expanded: []sqlColumn{id, name}}
	embed.Embed.Name = "people"
	first := setBranch{items: []setItem{directColumn, directColumn, directColumn}}
	next := setBranch{items: []setItem{directColumn, directColumn, literalNull}, union: true}
	stmts := []sqlStatement{{Columns: []sqlColumn{id, name, id}}}
	s := sqlStatement{Columns: []sqlColumn{embed, name}}
	if err := s.mergeSet([]setBranch{first, next}, stmts, nil); err != nil || s.Columns[1].NotNull || !s.Columns[0].Expanded[1].NotNull {
		t.Fatalf("incorrect embed offsets: %v, %v", s, err)
	}
	plain := setBranch{items: []setItem{directColumn}}
	null := setBranch{items: []setItem{literalNull}, union: true}
	array := id
	array.Array = true
	for _, tc := range []struct {
		column   sqlColumn
		branches []setBranch
		other    []sqlColumn
		want     string
	}{
		{name, []setBranch{plain}, []sqlColumn{id}, "branch count"},
		{name, []setBranch{plain, next}, []sqlColumn{id}, "width"},
		{name, []setBranch{plain, plain}, []sqlColumn{id, name}, "width"},
		{name, []setBranch{null, null}, []sqlColumn{id}, "Cast a NULL"},
		{name, []setBranch{plain, plain}, []sqlColumn{id}, "incompatible result types"},
		{array, []setBranch{plain, plain}, []sqlColumn{id}, "unsupported array"},
		{id, []setBranch{plain, plain}, []sqlColumn{array}, "unsupported array"},
	} {
		s := sqlStatement{Columns: []sqlColumn{tc.column}}
		if err := s.mergeSet(tc.branches, []sqlStatement{{Columns: tc.other}}, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q, got %v", tc.want, err)
		}
	}
	for _, op := range []string{" EXCEPT ", " INTERSECT DISTINCT "} {
		s := sqlStatement{Columns: []sqlColumn{name}}
		branches, err := (sqlStatement{Text: "SELECT name FROM people" + op + "SELECT NULL FROM people"}).setBranches("postgres")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.mergeSet(branches, []sqlStatement{{Columns: []sqlColumn{name}}}, nil); err != nil || !s.Columns[0].NotNull {
			t.Fatalf("%s added a row: %v, %v", op, s, err)
		}
	}
}

// TestNullIfProjections requires a cast where sqlc reports an unrelated
// Boolean or an unknown type. A cast fixes the type without eliminating NULL.
func TestNullIfProjections(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	for _, tc := range []struct{ query, want string }{
		{"SELECT NULLIF(name, '') AS label FROM people", "cannot infer the type of NULLIF for label"},
		{"SELECT (NULLIF(name, '')) AS label FROM people", "cannot infer the type of NULLIF for label"},
		{"SELECT ((NULLIF(name, ''))) AS label FROM people", "cannot infer the type of NULLIF for label"},
		{"SELECT sqlc.embed(p), NULLIF(p.name, '') AS label FROM people p", "cannot infer the type of NULLIF for label"},
		{"SELECT name AS label FROM people UNION ALL SELECT NULLIF(name,'') FROM people", "set branch 2: cannot infer the type of NULLIF"},
	} {
		data := []byte("-- name: Labels :many\n" + tc.query + ";")
		_, err := (model{}).analyzeFile("postgres", schema, "people.sql", data, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "Cast the expression") {
			t.Errorf("%s: expected %q, got %v", tc.query, tc.want, err)
		}
	}
	for _, query := range []string{
		"SELECT CAST(NULLIF(name, '') AS TEXT) AS label FROM people",
		"SELECT (CAST(NULLIF(name, '') AS TEXT)) AS label FROM people",
		"SELECT ((CAST((NULLIF(name, '')) AS TEXT))) AS label FROM people",
		"SELECT NULLIF(name, '')::text AS label FROM people",
		"SELECT (NULLIF(name, '')::text) AS label FROM people",
		"SELECT ((NULLIF(name, '')::text)) AS label FROM people",
	} {
		data := []byte("-- name: Labels :many\n" + query + ";")
		stmts, err := (model{}).analyzeFile("postgres", schema, "people.sql", data, nil)
		if err != nil {
			t.Errorf("%s: %v", query, err)
			continue
		}
		if got, err := stmts[0].Columns[0].scalar(); err != nil || got != "*string" {
			t.Errorf("%s: expected *string, got %s, %v", query, got, err)
		}
	}
}

// TestGroupedSQLiteCasts checks the case where sqlc drops the declared type
// of a parenthesized cast next to an embedded record.
func TestGroupedSQLiteCasts(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	const query = `-- name: Labels :many
SELECT sqlc.embed(p), ((CAST(NULLIF(p.name, '') AS TEXT))) AS label,
       (CAST(NULLIF(p.id, 1) AS INTEGER)) AS code,
       (CAST(NULLIF(p.id, 1) AS REAL)) AS score,
       (CAST(NULLIF(p.name, '') AS BLOB)) AS data
FROM people p;`
	stmts, err := analyzeSQL("sqlite", schema, "people.sql", []byte(query))
	if err != nil {
		t.Fatal(err)
	}
	s := stmts[0]
	if !s.adjustedResult || len(s.Columns) != 5 || len(s.Columns[0].Expanded) != 2 {
		t.Fatalf("unexpected cast or embed metadata: %+v", s)
	}
	for i, want := range []string{"*string", "*int64", "*float64", "*[]byte"} {
		if got, err := s.Columns[i+1].scalar(); err != nil || got != want {
			t.Errorf("column %d: expected %s, got %s, %v", i+1, want, got, err)
		}
	}
	for _, expr := range []string{
		"(CAST(NULLIF(name, '') AS TEXT)) + 1",
		"LENGTH((CAST(NULLIF(name, '') AS TEXT)))",
		"(LENGTH(CAST(NULLIF(name, '') AS TEXT)))",
		"(CAST(NULLIF(name, '') AS UNSUPPORTED))",
		"name",
	} {
		if typ := groupedCastType(outerSQL("sqlite", expr)); typ != "" {
			t.Errorf("%s inherited the inner type %s", expr, typ)
		}
	}
}

// TestUnresolvedBranch checks the diagnostic when sqlc cannot analyze a
// later SELECT independently of its original query.
func TestUnresolvedBranch(t *testing.T) {
	t.Setenv("PATH", "")
	s := sqlStatement{Text: "SELECT id FROM people UNION SELECT id FROM teams"}
	if err := s.resolveSet("sqlite", "", "report.sql", nil); err == nil || !strings.Contains(err.Error(), "cannot verify set result columns") {
		t.Fatal(err)
	}
}

// TestStoredSetSources preserves a transformed column from the same model
// and skips the physical columns already verified by sqlc.embed.
func TestStoredSetSources(t *testing.T) {
	m := model{Name: "Person", SQL: "people", Fields: []field{{Name: "Profile", SQL: "profile", Kind: "scalar"}}, storage: map[string]string{"profile": "JSON"}}
	c := sqlColumn{Name: "profile", Original: "profile", NotNull: true}
	c.Table.Name = m.SQL
	aliased := c
	aliased.Name = "other"
	if err := c.compatibleSetColumn(aliased, []model{m}); err != nil {
		t.Fatal(err)
	}
	embedded := sqlColumn{Expanded: []sqlColumn{{}, {}}}
	embedded.Embed.Name = "teams"
	s := sqlStatement{Columns: []sqlColumn{embedded, c}}
	const query = "SELECT t.id,t.name,p.profile FROM teams t JOIN people p ON p.id=t.id JOIN (SELECT id FROM a UNION ALL SELECT id FROM b) f ON f.id=t.id"
	if err := s.checkNestedSet("postgres", outerSQL("postgres", query)); err != nil {
		t.Fatal(err)
	}
}
