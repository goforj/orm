package main

import (
	"os/exec"
	"strings"
	"testing"
)

// FuzzModelSetSource keeps row identity independent of alias spelling and
// branch order. Only the selected side of the join changes between cases.
func FuzzModelSetSource(f *testing.F) {
	f.Add("left", false)
	f.Add("a.b", true)
	f.Add(`" UNION SELECT /*`, true)
	f.Fuzz(func(t *testing.T, name string, reverse bool) {
		if len(name) > 80 || strings.ContainsRune(name, 0) {
			t.Skip()
		}
		selection := modelSelection{
			dialect: "postgres", table: "people", required: true,
			columns: []sqlColumn{{Name: "id", Original: "id"}, {Name: "name", Original: "name"}},
		}
		a := sqlIdentifier("postgres", "a"+name)
		const plain = "SELECT id,name FROM people"
		join := " FROM people " + a + " LEFT JOIN people b ON b.id=" + a + ".id WHERE RIGHT(" + a + ".name, 1)='e'"
		for _, tc := range []struct {
			key, name string
			ok        bool
		}{{a, a, true}, {a, "b", false}, {"b", "b", false}} {
			arm := "SELECT " + tc.key + ".id, " + tc.name + ".name" + join
			query := plain + " UNION ALL (/* UNION */ " + arm + ")"
			if reverse {
				query = arm + " UNION ALL " + plain
			}
			if _, ok := selection.source(outerSQL("postgres", query)); ok != tc.ok {
				t.Fatalf("accepted = %v for %s", ok, query)
			}
		}
	})
}

// TestModelSource holds sqlc's metadata constant while changing the expressions
// that produced it. The JSON request omits the source alias on each column.
func TestModelSource(t *testing.T) {
	cols := []sqlColumn{{Name: "id", Original: "id"}, {Name: "name", Original: "name"}}
	for _, tc := range []struct {
		name, query, source string
		ok                  bool
	}{
		{"plain", "SELECT id, name FROM people", "", true},
		{"implicit source", "SELECT id, name FROM people a", "a", true},
		{"multiple implicit sources", "SELECT id, name FROM people a, people b", "", false},
		{"alias", "SELECT a.id, a.name FROM people AS a JOIN people b ON b.id = a.id", "a", true},
		{"second alias", "select b.id, b.name from people a join people b on b.id = a.id", "b", true},
		{"quoted alias", `SELECT "a"."id", "a".name FROM people AS "a"`, `"a"`, true},
		{"expanded alias", `SELECT a.id, a.name FROM people AS "a"`, "a", true},
		{"qualified table", "SELECT people.id, people.name FROM public.people WHERE id = $1", "people", true},
		{"qualified fields", "SELECT public.people.id, public.people.name FROM public.people", "public.people", true},
		{"different schemas", "SELECT live.people.id, old.people.name FROM live.people JOIN old.people ON true", "", false},
		{"unrelated schema", "SELECT old.people.id, old.people.name FROM public.people", "", false},
		{"implicit name", "SELECT p.id id, p.name name FROM people p", "p", true},
		{"positional aliases", "SELECT p.id, p.name FROM people AS p(name,id)", "", false},
		{"positional aliases without AS", "SELECT p.id, p.name FROM people p(name,id)", "", false},
		{"function in from", "SELECT p.id, p.name FROM people(1) p", "", false},
		{"inline comments", "SELECT p.id, --next field\np.name FROM people p", "p", true},
		{"distinct", "SELECT DISTINCT a.id, a.name FROM people a", "a", true},
		{"distinct on", "SELECT DISTINCT ON (a.id) a.id, a.name FROM people a ORDER BY a.id", "a", true},
		{"plain and qualified", "SELECT a.id, name FROM people a", "a", true},
		{"explicit name", "SELECT ALL a.id AS id, a.name AS name FROM people a", "a", true},
		{"nested filter", "SELECT p.id, p.name FROM people p WHERE EXISTS (SELECT 1 FROM people UNION SELECT 1 FROM people)", "p", true},
		{"comments", "SELECT a.id, /* b.name */ a.name FROM people a -- UNION\n WHERE a.name='x'' UNION SELECT y'", "a", true},
		{"cte", "WITH ids AS (SELECT id FROM people) SELECT p.id,p.name FROM ids JOIN people p ON ids.id=p.id", "p", true},
		{"valid union", "SELECT a.id,a.name FROM people a UNION ALL SELECT b.id,b.name FROM people b", "a", true},
		{"valid intersection", "SELECT id,name FROM people INTERSECT SELECT id,name FROM people", "", true},
		{"unverified nullability", "SELECT id,name FROM people UNION SELECT b.id,b.name FROM jobs j LEFT JOIN people b ON b.id=j.id", "", false},
		{"preserved left", "SELECT id,name FROM people UNION ALL SELECT b.id,b.name FROM people b LEFT OUTER JOIN jobs j ON j.id=b.id WHERE j.id IS NULL", "", true},
		{"preserved right", "SELECT id,name FROM people UNION ALL SELECT b.id,b.name FROM jobs j RIGHT JOIN people b ON j.id=b.id", "", true},
		{"nullable left", "SELECT id,name FROM people UNION SELECT id,name FROM people RIGHT OUTER JOIN jobs j ON people.id=j.pid", "", false},
		{"full join", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM people p FULL OUTER JOIN jobs j ON p.id=j.id", "", false},
		{"optional join group", "SELECT id,name FROM people UNION SELECT b.id,b.name FROM jobs j LEFT JOIN (jobs k JOIN people b ON k.id=b.id) ON j.id=k.id", "", false},
		{"preserved after group", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM jobs j LEFT JOIN (jobs k JOIN people b ON k.id=b.id) ON j.id=k.id JOIN people p ON p.id=j.id", "", true},
		{"preserved after outer join", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM jobs j LEFT JOIN people b ON j.id=b.id RIGHT JOIN people p ON p.id=j.id", "", true},
		{"right join in group", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM people p JOIN (jobs j RIGHT JOIN jobs k ON j.id=k.id) ON k.id=p.id", "", true},
		{"function and join", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM people p LEFT JOIN jobs j ON LEFT(p.name,1)='A' WHERE RIGHT(p.name,1)='e'", "", true},
		{"wrong self join side", "SELECT id,name FROM people UNION SELECT other.id,other.name FROM people p LEFT JOIN people other ON other.id<>p.id", "", false},
		{"preserved self join side", "SELECT id,name FROM people UNION SELECT p.id,p.name FROM people p LEFT JOIN people other ON other.id<>p.id", "", true},
		{"different table", "SELECT id,name FROM people EXCEPT SELECT id,name FROM projects", "", false},
		{"returning", "UPDATE people SET name = 'a' RETURNING id, name", "", true},
		{"cte delete", "WITH ids AS (SELECT id FROM people) DELETE FROM people WHERE id IN (SELECT id FROM ids) RETURNING id, name", "", true},
		{"self join", "SELECT a.id,b.name FROM people a JOIN people b ON a.id<>b.id", "", false},
		{"left join", "SELECT a.id,b.name FROM people a LEFT JOIN people b ON a.id=b.id", "", false},
		{"different quoted aliases", `SELECT "A".id,"a".name FROM people "A" JOIN people "a" ON true`, "", false},
		{"derived source", "SELECT x.id,x.name FROM (SELECT a.id,b.name FROM people a JOIN people b ON true) x", "", false},
		{"shadowing CTE", "WITH people AS (SELECT a.id,b.name FROM people a, people b) SELECT id,name FROM people", "", false},
		{"subquery", "SELECT a.id,(SELECT name FROM people LIMIT 1) AS name FROM people a", "", false},
		{"coalesced", "SELECT a.id, coalesce(b.name,a.name) AS name FROM people a LEFT JOIN people b ON true", "", false},
		{"second arm", "SELECT id,name FROM people UNION ALL SELECT a.id,b.name FROM people a, people b", "", false},
		{"unbalanced open", "SELECT id,name FROM people WHERE (id=2", "", false},
		{"unbalanced close", "SELECT id,name FROM people WHERE id=2)", "", false},
		{"mixed returning", "UPDATE people a SET name = 'x' FROM people b RETURNING a.id, b.name", "", false},
		{"invalid list", "SELECT a.id a.name FROM people a", "", false},
		{"missing column", "SELECT a.id, FROM people a", "", false},
		{"missing source", "SELECT id, name", "", false},
		{"missing select", "SELECT id,name FROM people UNION VALUES (1, 'x')", "", false},
		{"insert returning", "INSERT INTO people (id,name) VALUES (1,'Ann') RETURNING id,name", "", true},
		{"insert without into", "INSERT people RETURNING id,name", "", false},
		{"wrong insert target", "INSERT INTO jobs (id,name) VALUES (1,'Ann') RETURNING id,name", "", false},
		{"delete without from", "DELETE people RETURNING id,name", "", false},
		{"grouped join", "SELECT p.id,p.name FROM people p JOIN jobs j USING (id) GROUP BY p.id,p.name ORDER BY p.id", "p", true},
		{"returning other alias", "UPDATE people p SET name='x' FROM people x WHERE p.id<>x.id RETURNING x.id,x.name", "x", true},
		{"returning using", "DELETE FROM jobs USING people x WHERE jobs.id=x.id RETURNING x.id,x.name", "x", true},
		{"using derived", "DELETE FROM people p USING (SELECT a.id,b.name FROM people a, people b) x RETURNING x.id,x.name", "", false},
		{"aliased join", "SELECT p.id,p.name FROM (people p JOIN jobs j ON p.id=j.id) x JOIN (SELECT a.id,b.name FROM people a, people b) p ON true", "", false},
		{"aliased join columns", "SELECT x.id,x.name FROM (people x JOIN jobs j ON true) x(name,id)", "", false},
		{"nested join", "SELECT p.id,p.name FROM ((people p JOIN jobs j ON true) JOIN teams t ON true) WHERE p.id=2", "p", true},
		{"nested derived", "SELECT x.id,x.name FROM ((SELECT a.id,b.name FROM people a, people b)) x", "", false},
		{"missing returning", "DELETE FROM people", "", false},
		{"missing verb", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := modelSelection{dialect: "postgres", table: "people", columns: cols}
			source, ok := selection.source(outerSQL("postgres", tc.query))
			if ok != tc.ok || ok && source != tc.source {
				t.Fatalf("source = %q, accepted = %v for %s", source, ok, tc.query)
			}
		})
	}
}

// TestMissingModelColumns rejects inconsistent embed offsets before selecting
// an unrelated column as the first field of a model.
func TestMissingModelColumns(t *testing.T) {
	m := modelSelection{dialect: "postgres", table: "people", offset: 1, columns: []sqlColumn{{Original: "id"}}}
	if _, ok := m.source(outerSQL(m.dialect, "SELECT p.id FROM people p")); ok {
		t.Fatal("missing leading result column accepted")
	}
	if m.sqlName("", m.table) {
		t.Fatal("empty identifier matched the table")
	}
}

// TestSourceComments distinguishes arithmetic and line comments in SQL
// accepted by multiple drivers with different meanings.
func TestSourceComments(t *testing.T) {
	m := modelSelection{table: "people", columns: []sqlColumn{{Name: "id", Original: "id"}, {Name: "name", Original: "name"}}}
	sql := "SELECT id,name FROM people WHERE id=1--2 UNION SELECT a.id,b.name FROM people a, people b"
	for _, dialect := range []string{"mysql", "sqlite", "postgres"} {
		if _, ok := m.source(outerSQL(dialect, sql)); ok != (dialect != "mysql") {
			t.Fatalf("accepted = %v on %s", ok, dialect)
		}
	}
	if _, ok := m.source(outerSQL("mysql", "SELECT id, # comment\n name FROM people")); !ok {
		t.Fatal("MySQL line comment hid a column")
	}
}

// TestEmbeddedSource checks the offset after a scalar expression and the
// aliases in subsequent branches that sqlc leaves out of its metadata.
func TestEmbeddedSource(t *testing.T) {
	selection := modelSelection{
		table: "people", offset: 1,
		columns: []sqlColumn{{Name: "id", Original: "id"}, {Name: "name", Original: "name"}},
	}
	first := "SELECT coalesce(p.name, 'a,b'), p.id, p.name, p.id FROM people p"
	for _, tc := range []struct {
		query string
		ok    bool
	}{
		{first, true},
		{first + " UNION ALL SELECT a.name, a.id, a.name, a.id FROM people a", true},
		{first + " UNION ALL SELECT a.name, a.id, b.name, a.id FROM people a JOIN people b ON true", false},
		{"SELECT p.id FROM people p", false},
	} {
		if _, ok := selection.source(outerSQL("sqlite", tc.query)); ok != tc.ok {
			t.Fatalf("accepted = %v for %s", ok, tc.query)
		}
	}
}

// TestNullableModelJoin checks that the suggested sqlc.embed can use the
// actual table name and that a partial model gets a projection instead.
func TestNullableModelJoin(t *testing.T) {
	m := model{Name: "Person", SQL: "people", Fields: []field{{Name: "ID", SQL: "id", Kind: "scalar"}}}
	id := sqlColumn{Name: "id", Original: "id"}
	id.Table.Name = m.SQL
	s := sqlStatement{
		Text:    "SELECT p.id FROM jobs j LEFT JOIN people p ON j.owner=p.id",
		Columns: []sqlColumn{id}, tables: map[string]int{"people": 2},
	}
	if _, err := s.result(&sqlMethods{}, m, "sqlite", []model{m}, true); err == nil || !strings.Contains(err.Error(), "distinct SQL alias") || strings.Contains(err.Error(), "sqlc.embed") {
		t.Fatal("expected a projection for a partially mapped table", err)
	}
	s.tables[m.SQL] = 1
	for _, tc := range []struct{ source, want string }{
		{"", "sqlc.embed(people)"},
		{"public.people", "sqlc.embed(people)"},
		{"p", "sqlc.embed(p)"},
		{`"team member"`, "a simple table alias such as t with sqlc.embed(t)"},
	} {
		if err := s.nullableModelError(m, tc.source); !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q for %q, got %v", tc.want, tc.source, err)
		}
	}
}

// TestEmbeddedScanOrder exercises private names, storage keys and mapping reuse
// without requiring sqlc or a running server.
func TestEmbeddedScanOrder(t *testing.T) {
	id := field{Name: "ID", SQL: "id", Kind: "scalar"}
	name := field{Name: "Name", SQL: "name", Kind: "scalar"}
	m := model{Name: "Person", SQL: "people", Fields: []field{id, name}}
	layout := modelLayout{reordered: true, fields: []field{name, id}}
	var out sqlMethods
	for range 2 {
		if got := out.embedMapping(m, layout); got != "ormEmbeddedPerson" {
			t.Fatalf("unexpected binding %s", got)
		}
	}
	if strings.Count(out.String(), "var ormEmbeddedPerson") != 1 || !strings.Contains(out.String(), "m.Keys = m.Columns[:1:1]") {
		t.Fatal(out.String())
	}
	m.KeyParts = []field{id, name}
	var composite sqlMethods
	composite.embedMapping(m, layout)
	if strings.Contains(composite.String(), "m.Keys =") {
		t.Fatal("compound key order was changed")
	}
	var col sqlColumn
	col.Embed.Name = m.SQL
	if _, _, err := col.embeddedModel([]model{m}); err == nil || !strings.Contains(err.Error(), "every table column") {
		t.Fatal("expected a diagnostic for a partially mapped table", err)
	}
	if _, _, err := col.embeddedModel(nil); err == nil || !strings.Contains(err.Error(), "keyed model") {
		t.Fatal("expected a diagnostic for an absent model", err)
	}
}

// TestSourceIdentifiers keeps MySQL table aliases case sensitive while allowing
// PostgreSQL and SQLite to resolve unquoted names using their own rules.
func TestSourceIdentifiers(t *testing.T) {
	selection := modelSelection{table: "people", columns: []sqlColumn{{Name: "id", Original: "id"}, {Name: "name", Original: "name"}}}
	const comma = "SELECT id,name FROM people UNION ALL SELECT p.id,p.name FROM people p, jobs j RIGHT JOIN jobs k ON k.id=j.id"
	for _, tc := range []struct {
		dialect, query, want string
		ok                   bool
	}{
		{"mysql", "SELECT `a`.`id`, `a`.name FROM `people` `a` WHERE name = 'JOIN people'", "`a`", true},
		{"sqlite", "UPDATE OR IGNORE people SET name='x' RETURNING id,name", "", true},
		{"sqlite", "INSERT OR REPLACE INTO people(id,name) VALUES (1,'Ann') RETURNING id,name", "", true},
		{"mysql", "SELECT a.ID,a.NAME FROM people a", "a", true},
		{"mysql", "SELECT \"id\",name FROM people", "", false},
		{"sqlite", "SELECT [a].[id], [a].[name] FROM [people] [a]", "[a]", true},
		{"mysql", "SELECT a.id,a.name FROM people A JOIN (SELECT id,name FROM people) a ON true", "", false},
		{"mysql", "SELECT P.id,p.name FROM people P JOIN people p ON P.id<>p.id", "", false},
		{"postgres", "SELECT P.id,p.name FROM people AS p", "p", true},
		{"sqlite", "SELECT P.id,p.name FROM people AS p", "p", true},
		{"postgres", `SELECT "P".id,p.name FROM people "P" JOIN people p ON true`, "", false},
		{"postgres", comma, "", true},
		{"mysql", comma, "", true},
		{"sqlite", comma, "", false},
	} {
		selection.dialect = tc.dialect
		source, ok := selection.source(outerSQL(tc.dialect, tc.query))
		if ok != tc.ok || source != tc.want {
			t.Errorf("%s: got %q, %t for %s", tc.dialect, source, ok, tc.query)
		}
	}
}

// TestSQLModelOrigins exercises both scan paths with real sqlc metadata.
// sqlc describes only the first SELECT in a set, so a later arm must never
// combine an ID from one record with the name of a different record.
func TestSQLModelOrigins(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const people = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	person := model{Name: "Person", SQL: "people", Fields: []field{
		{Name: "ID", SQL: "id", Type: "int64", Kind: "scalar", NotNull: true},
		{Name: "Name", SQL: "name", Type: "string", Kind: "scalar", NotNull: true},
	}}
	const mixed = " UNION ALL SELECT a.id, b.name FROM people a JOIN people b ON a.id <> b.id"
	for _, tc := range []struct {
		name, dialect, query string
		valid                bool
	}{
		{"plain", "postgres", "SELECT a.id, a.name FROM people a", true},
		{"unquoted alias", "postgres", "SELECT A.id, a.name FROM people AS a", true},
		{"sqlite alias", "sqlite", "SELECT A.id, a.name FROM people AS a", true},
		{"only", "postgres", "SELECT a.id, a.name FROM ONLY people a", true},
		{"grouped", "postgres", "SELECT a.id, a.name FROM people a GROUP BY a.id, a.name", true},
		{"qualified keyword", "postgres", "SELECT a.id, a.name FROM people a JOIN jobs j ON j.id=a.id GROUP BY j.order, ROLLUP(a.id,a.name)", false},
		{"grouping sets", "postgres", "SELECT a.id, a.name FROM people a GROUP BY GROUPING SETS ((a.id,a.name),(a.id))", false},
		{"cube", "postgres", "SELECT a.id, a.name FROM people a GROUP BY CUBE(a.id,a.name) HAVING a.id IS NOT NULL", false},
		{"rollup", "postgres", "SELECT a.id, a.name FROM people a GROUP BY ROLLUP(a.id,a.name) HAVING a.id IS NOT NULL", false},
		{"mysql rollup", "mysql", "SELECT a.id, a.name FROM people a GROUP BY a.id, a.name WITH ROLLUP HAVING a.id IS NOT NULL", false},
		{"only parenthesized", "postgres", "SELECT a.id, a.name FROM ONLY (people) a", true},
		{"join group", "postgres", "SELECT a.id, a.name FROM (people a JOIN jobs j ON j.id=a.id)", true},
		{"set operand", "postgres", "SELECT a.id, a.name FROM people a UNION ALL (SELECT id, name FROM people)", true},
		{"left function", "postgres", "SELECT a.id,a.name FROM people a UNION ALL SELECT b.id,b.name FROM people b WHERE LEFT(b.name,1)='B'", true},
		{"right function", "mysql", "SELECT a.id,a.name FROM people a UNION ALL SELECT b.id,b.name FROM people b WHERE RIGHT(b.name,1)='b'", true},
		{"preserved right", "postgres", "SELECT a.id,a.name FROM people a UNION ALL SELECT b.id,b.name FROM jobs j RIGHT JOIN people b ON j.id=b.id", true},
		{"later grouped optional", "postgres", "SELECT a.id,a.name FROM people a UNION ALL SELECT b.id,b.name FROM jobs j LEFT JOIN (people b JOIN people p ON p.id=b.id) ON j.id=b.id", false},
		{"dollar quote", "postgres", "SELECT a.id, a.name FROM people a WHERE a.name=$q$($q$", true},
		{"escape literal", "postgres", `SELECT a.id, a.name FROM people a WHERE a.name=E'a\'('`, true},
		{"nested comment", "postgres", "SELECT a.id, a.name FROM people a WHERE a.name='normal' /* outer /*inner*/ ( */", true},
		{"mysql escape", "mysql", `SELECT a.id, a.name FROM people a WHERE a.name='a\'('`, true},
		{"mysql mix", "mysql", "SELECT a.id, a.name FROM people a" + mixed, false},
		{"mysql escaped mix", "mysql", `SELECT a.id, a.name FROM people a WHERE a.name='a\'b'` + mixed, false},
		{"mysql executable comment", "mysql", "SELECT a.id, a.name FROM people a /*!" + mixed + " */", false},
		{"postgres grouped mix", "postgres", "SELECT a.id, a.name FROM people a UNION ALL (SELECT a.id, b.name FROM people a JOIN people b ON a.id <> b.id)", false},
	} {
		for _, embed := range []bool{false, true} {
			query, name := tc.query, tc.name
			if embed {
				name += "/embed"
				query = "SELECT sqlc.embed(a) FROM " + strings.SplitN(tc.query, " FROM ", 2)[1]
			}
			t.Run(name, func(t *testing.T) {
				schema := people
				if tc.dialect == "postgres" {
					schema += ` CREATE TABLE jobs (id BIGINT NOT NULL, "order" BIGINT NOT NULL);`
				}
				stmts, err := analyzeSQL(tc.dialect, schema, "person.sql", []byte("-- name: Browse :many\n"+query+";\n"))
				if embed && !tc.valid {
					if err == nil || !strings.Contains(err.Error(), "cannot trace sqlc.embed") {
						t.Fatalf("expected an embedded source error, got %v", err)
					}
					return
				}
				if err != nil || len(stmts) != 1 {
					t.Fatalf("analysis returned %d statements, %v", len(stmts), err)
				}
				var methods sqlMethods
				err = stmts[0].render(&methods, person, "person.sql", tc.dialect, []model{person})
				if !tc.valid {
					if err == nil || !strings.Contains(err.Error(), "cannot map Person") {
						t.Fatalf("expected a model source error, got %v", err)
					}
					return
				}
				want := "statement.Models("
				if embed {
					want = "d.Model("
				}
				if err != nil || !strings.Contains(methods.String(), want) {
					t.Fatalf("expected %q for %s, got %v\n%s", want, query, err, methods.String())
				}
			})
		}
	}
}

// TestOptionalSQLSources covers PostgreSQL joins whose columns sqlc describes
// as required even though an unmatched row returns NULL in every position.
func TestOptionalSQLSources(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = `CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE jobs (id BIGINT NOT NULL PRIMARY KEY, person_id BIGINT NOT NULL);`
	person := model{Name: "Person", SQL: "people", Key: "int64", KeySQL: "id", KeyField: "ID", Fields: []field{
		{Name: "ID", SQL: "id", Type: "int64", Kind: "scalar", NotNull: true},
		{Name: "Name", SQL: "name", Type: "string", Kind: "scalar", NotNull: true},
	}}
	const group = "(people x JOIN people y ON x.id=y.id)"
	const absent = "jobs k LEFT JOIN " + group + " ON k.person_id=x.id"
	const present = group + " LEFT JOIN jobs k ON k.person_id=x.id"
	const update = "UPDATE jobs j SET person_id=0 FROM "
	const returning = " WHERE j.id=k.id RETURNING "
	for _, tc := range []struct{ label, query, want string }{
		{"missing model", update + absent + returning + "x.id,x.name", "nullable key"},
		{"simple join", update + "jobs k LEFT JOIN people x ON k.person_id=x.id" + returning + "x.id,x.name", "nullable key"},
		{"embedded write", update + absent + returning + "sqlc.embed(x)", "d.Optional("},
		{"projected write", update + absent + returning + "x.name AS label", "Label *string"},
		{"unqualified write", update + "jobs k LEFT JOIN people x ON k.person_id=x.id" + returning + "name AS label", "Label *string"},
		{"unqualified group", update + "jobs k LEFT JOIN (people x JOIN jobs z ON x.id=z.person_id) ON k.person_id=x.id" + returning + "name AS label", "Label *string"},
		{"cast write", update + absent + returning + "CAST(x.name AS TEXT) AS label", "Label *string"},
		{"cast read", "SELECT CAST(x.name AS TEXT) AS label FROM " + absent, "Label *string"},
		{"write fallback", update + absent + returning + "COALESCE(x.name, '') AS label", "Label string"},
		{"write nullif", update + absent + returning + "CAST(NULLIF(x.name, 'Ann') AS TEXT) AS label", "Label *string"},
		{"write nullif without cast", update + absent + returning + "NULLIF(x.name, 'Ann') AS label", "cannot infer the type of NULLIF"},
		{"preserved unqualified", update + "people x LEFT JOIN jobs k ON k.person_id=x.id WHERE j.id=x.id RETURNING name AS label", "Label string"},
		{"preserved write", update + present + " WHERE j.id=x.id RETURNING x.id,x.name", "[]Person, error"},
		{"embedded read", "SELECT sqlc.embed(x) FROM " + absent, "d.Optional("},
		{"complete read", "SELECT x.id,x.name FROM " + absent, "nullable key"},
		{"projected read", "SELECT x.name AS label FROM " + absent, "Label *string"},
		{"projected set", "SELECT name AS label FROM people UNION ALL SELECT x.name FROM " + absent, "Label *string"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			stmts, err := person.analyzeFile("postgres", schema, "people.sql", []byte("-- name: Lookup :many\n"+tc.query+";"), []model{person})
			if tc.want == "cannot infer the type of NULLIF" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var out sqlMethods
			err = stmts[0].render(&out, person, "people.sql", "postgres", []model{person})
			if tc.want == "nullable key" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("expected %q, got %v\n%s", tc.want, err, out.String())
			}
		})
	}
}

// TestSQLSourceDialects verifies the original names that sqlc reports when
// a dialect changes the spelling of a column or qualifies a returned record.
func TestSQLSourceDialects(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = "CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL);"
	person := model{Name: "Person", SQL: "people", Key: "int64", KeySQL: "id", KeyField: "ID", Fields: []field{
		{Name: "ID", SQL: "id", Type: "int64", Kind: "scalar", NotNull: true},
		{Name: "Name", SQL: "name", Type: "string", Kind: "scalar", NotNull: true},
	}}
	for _, tc := range []struct {
		name, dialect, query string
		direct               bool
	}{
		{"quoted alias", "postgres", `SELECT "P".* FROM people AS "P"`, true},
		{"mixed alias spelling", "postgres", `SELECT p.id,"p".name FROM people p`, true},
		{"separator before mixed union", "postgres", "SELECT p.id,p.name FROM people p WHERE p.id > 1_000. UNION ALL SELECT p.id,q.name FROM people p JOIN people q ON p.id<>q.id", false},
		{"except key coercion", "postgres", "SELECT id, name FROM people EXCEPT SELECT 0::double precision, 'Ann'", false},
		{"intersect key coercion", "postgres", "SELECT id, name FROM people INTERSECT SELECT 1::double precision, 'Ann'", false},
		{"filter by existence", "postgres", "SELECT p.id, p.name FROM people p WHERE NOT EXISTS (SELECT 1 FROM people x WHERE x.id = p.id AND x.name = 'Ann')", true},
		{"inheritance", "postgres", "SELECT people.id, people.name FROM people *", true},
		{"sample", "postgres", "SELECT people.id, people.name FROM people TABLESAMPLE BERNOULLI (100)", true},
		{"mysql case", "mysql", "SELECT ID, NAME FROM people", true},
		{"mysql qualifier", "mysql", "SELECT p.ID, p.NAME FROM people p", true},
		{"straight join left", "mysql", "SELECT people.* FROM people STRAIGHT_JOIN people AS peers ON peers.id=people.id", true},
		{"straight join alias", "mysql", "SELECT p.* FROM people AS p STRAIGHT_JOIN people AS peers ON peers.id=p.id", true},
		{"straight join right", "mysql", "SELECT peers.* FROM people AS p STRAIGHT_JOIN people AS peers ON peers.id=p.id", true},
		{"straight join mixed", "mysql", "SELECT p.id,q.name FROM people p STRAIGHT_JOIN people q ON p.id<>q.id", false},
		{"straight join modifier", "mysql", "SELECT STRAIGHT_JOIN p.* FROM people p JOIN people q ON p.id=q.id", true},
		{"distinctrow", "mysql", "SELECT DISTINCTROW p.* FROM people p", true},
		{"high priority", "mysql", "SELECT HIGH_PRIORITY p.* FROM people p", true},
		{"stacked modifiers", "mysql", "SELECT DISTINCT SQL_SMALL_RESULT p.* FROM people p", true},
		{"found rows", "mysql", "SELECT SQL_CALC_FOUND_ROWS p.* FROM people p LIMIT 1", true},
		{"straight join alias on postgres", "postgres", "SELECT straight_join.* FROM people straight_join", true},
		{"mysql quotes", "mysql", "SELECT `ID`, `NAME` FROM people", true},
		{"index hint", "mysql", "SELECT people.id, people.name FROM people USE INDEX (PRIMARY)", true},
		{"mysql partition", "mysql", "SELECT people.id, people.name FROM people PARTITION (p0)", true},
		{"mysql partition alias", "mysql", "SELECT p.id, p.name FROM people PARTITION (p0) AS p", true},
		{"no index", "sqlite", "SELECT people.id, people.name FROM people NOT INDEXED", true},
		{"insert", "postgres", "INSERT INTO people (id, name) VALUES (1, 'Ann') RETURNING id, name", true},
		{"update", "postgres", "UPDATE people p SET name='x' RETURNING p.id, name", true},
		{"other person", "postgres", "UPDATE people p SET name='x' FROM people x WHERE p.id<>x.id RETURNING x.id, x.name", true},
		{"derived row", "postgres", "UPDATE people p SET name='x' FROM (SELECT a.id,b.name FROM people a JOIN people b ON a.id<>b.id) x WHERE p.id=x.id RETURNING x.id,x.name", false},
		{"positional names", "postgres", "UPDATE people p SET name='x' FROM people x(name,id) WHERE true RETURNING x.id,x.name", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkModelSource(t, person, tc.dialect, schema, tc.query, tc.direct)
		})
	}
}

// TestQualifiedKeywords checks actual sqlc metadata as well as the names in
// later set branches, where sqlc only reports the first branch's columns.
func TestQualifiedKeywords(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	for _, key := range []string{"from", "union", "intersect", "except", "order"} {
		t.Run(key, func(t *testing.T) {
			schema := `CREATE TABLE people (id BIGINT NOT NULL PRIMARY KEY, "` + key + `" TEXT NOT NULL);`
			person := model{Name: "Person", SQL: "people", Key: "int64", KeySQL: "id", KeyField: "ID", Fields: []field{
				{Name: "ID", SQL: "id", Type: "int64", Kind: "scalar", NotNull: true},
				{Name: "Value", SQL: key, Type: "string", Kind: "scalar", NotNull: true},
			}}
			read := "SELECT p.id,p." + key + " FROM people p WHERE p." + key + " IS NOT NULL"
			checkModelSource(t, person, "postgres", schema, read, true)
			checkModelSource(t, person, "postgres", schema, read+" UNION ALL "+read, true)
			mixed := "SELECT p.id,q." + key + " FROM people p JOIN people q ON p.id<>q.id"
			checkModelSource(t, person, "postgres", schema, read+" AND p.id > 1. UNION ALL "+mixed, false)
		})
	}
}

// TestQuotedUnionKey protects records with two columns that differ only by
// case. sqlc supplies no metadata for the second branch of the UNION.
func TestQuotedUnionKey(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	const schema = `CREATE TABLE people ("ID" BIGINT NOT NULL PRIMARY KEY, id BIGINT NOT NULL, name TEXT NOT NULL);`
	person := model{Name: "Person", SQL: "people", Key: "int64", KeySQL: "ID", KeyField: "ID", Fields: []field{
		{Name: "ID", SQL: "ID", Type: "int64", Kind: "scalar", NotNull: true},
		{Name: "OtherID", SQL: "id", Type: "int64", Kind: "scalar", NotNull: true},
		{Name: "Name", SQL: "name", Type: "string", Kind: "scalar", NotNull: true},
	}}
	const first = `SELECT p."ID", p.id, p.name FROM people p UNION ALL `
	checkModelSource(t, person, "postgres", schema, first+`SELECT p."ID", p.id, p.name FROM people p`, true)
	checkModelSource(t, person, "postgres", schema, first+`SELECT p.id, p.id, p.name FROM people p`, false)
}

// checkModelSource requires a full model or an actionable identity error.
// Falling back to a projection would silently change the generated Go API.
func checkModelSource(t *testing.T, person model, dialect, schema, query string, direct bool) {
	t.Helper()
	stmts, err := analyzeSQL(dialect, schema, "person.sql", []byte("-- name: Browse :many\n"+query+";\n"))
	if err != nil || len(stmts) != 1 {
		t.Fatalf("analysis of %s returned %d statements, %v", query, len(stmts), err)
	}
	result, err := stmts[0].result(&sqlMethods{}, person, dialect, []model{person}, strings.HasPrefix(query, "SELECT"))
	if direct {
		if err != nil || !result.full {
			t.Fatalf("expected Person for %s, got %q, %v", query, result.name, err)
		}
	} else if err == nil || !strings.Contains(err.Error(), "cannot map Person") {
		t.Fatalf("expected a model source error for %s, got %q, %v", query, result.name, err)
	}
}

// TestReturningColumns keeps the writer's own values required when an
// optional source supplies other columns from the same statement.
func TestReturningColumns(t *testing.T) {
	id := sqlColumn{Name: "id", Original: "id", NotNull: true}
	id.Table.Name = "jobs"
	name := sqlColumn{Name: "label", Original: "name", NotNull: true}
	name.Table.Name = "people"
	const write = "DELETE FROM jobs j USING jobs k LEFT JOIN people x ON x.id=k.person_id WHERE j.id=k.id"
	for _, tc := range []struct {
		text     string
		nullable bool
	}{
		{write, false},
		{write + " RETURNING j.id,name AS label", true},
		{write + " RETURNING j.id,x.name AS label", true},
		{write + " RETURNING j.id,COALESCE(x.name,'') AS label", false},
		{write + " RETURNING j.id,j.id AS label", false},
	} {
		s := sqlStatement{Text: tc.text, Columns: []sqlColumn{id, name}}
		if err := s.resolveProjection("postgres"); err != nil {
			t.Fatal(err)
		}
		if !s.Columns[0].NotNull || s.Columns[1].NotNull == tc.nullable || s.adjustedResult != tc.nullable {
			t.Errorf("%s: got %+v", tc.text, s.Columns)
		}
	}
	// An :exec statement has no scan destinations, even when the SQL
	// contains a RETURNING clause.
	exec := sqlStatement{Text: write + " RETURNING x.name", Cmd: ":exec"}
	if err := exec.resolveProjection("postgres"); err != nil || exec.adjustedResult {
		t.Fatalf("unexpected result metadata for :exec: %v, %v", exec, err)
	}
}
