package main

import (
	"strings"
	"testing"
)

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
		{"mysql", "SELECT `a`.`id`, `a`.name FROM `people` `a` WHERE name = 'JOIN people'", "`a`", true},
		{"sqlite", "SELECT [a].[id], [a].[name] FROM [people] [a]", "[a]", true},
		{"qualified table", "SELECT people.id, people.name FROM public.people WHERE id = $1", "people", true},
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
		{"different table", "SELECT id,name FROM people EXCEPT SELECT id,name FROM projects", "", false},
		{"returning", "UPDATE people SET name = 'a' RETURNING id, name", "", true},
		{"cte delete", "WITH ids AS (SELECT id FROM people) DELETE FROM people WHERE id IN (SELECT id FROM ids) RETURNING id, name", "", true},
		{"self join", "SELECT a.id,b.name FROM people a JOIN people b ON a.id<>b.id", "", false},
		{"left join", "SELECT a.id,b.name FROM people a LEFT JOIN people b ON a.id=b.id", "", false},
		{"different quoted aliases", `SELECT "A".id,"a".name FROM people "A" JOIN people "a" ON true`, "", false},
		{"different bare aliases", "SELECT a.id,a.name FROM people A JOIN (SELECT id,name FROM people) a ON true", "", false},
		{"derived source", "SELECT x.id,x.name FROM (SELECT a.id,b.name FROM people a JOIN people b ON true) x", "", false},
		{"shadowing CTE", "WITH people AS (SELECT a.id,b.name FROM people a, people b) SELECT id,name FROM people", "", false},
		{"subquery", "SELECT a.id,(SELECT name FROM people LIMIT 1) AS name FROM people a", "", false},
		{"coalesced", "SELECT a.id, coalesce(b.name,a.name) AS name FROM people a LEFT JOIN people b ON true", "", false},
		{"second arm", "SELECT id,name FROM people UNION ALL SELECT a.id,b.name FROM people a, people b", "", false},
		{"mysql subtraction", "SELECT id,name FROM people WHERE id=1--2 UNION SELECT a.id,b.name FROM people a, people b", "", false},
		{"unbalanced open", "SELECT id,name FROM people WHERE (id=2", "", false},
		{"unbalanced close", "SELECT id,name FROM people WHERE id=2)", "", false},
		{"mixed returning", "UPDATE people a SET name = 'x' FROM people b RETURNING a.id, b.name", "", false},
		{"invalid list", "SELECT a.id a.name FROM people a", "", false},
		{"missing column", "SELECT a.id, FROM people a", "", false},
		{"missing source", "SELECT id, name", "", false},
		{"missing select", "SELECT id,name FROM people UNION VALUES (1, 'x')", "", false},
		{"missing returning", "DELETE FROM people", "", false},
		{"missing verb", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := modelSelection{table: "people", columns: cols}
			source, ok := selection.source(tc.query)
			if ok != tc.ok || ok && source != tc.source {
				t.Fatalf("source = %q, accepted = %v for %s", source, ok, tc.query)
			}
		})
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
		if _, ok := selection.source(tc.query); ok != tc.ok {
			t.Fatalf("accepted = %v for %s", ok, tc.query)
		}
	}
}

// TestPartialModelJoin avoids suggesting an embed when the model leaves an
// unmapped column in the table and therefore cannot scan a star.
func TestPartialModelJoin(t *testing.T) {
	m := model{Name: "Person", SQL: "people", Fields: []field{{Name: "ID", SQL: "id", Kind: "scalar"}}}
	id := sqlColumn{Name: "id", Original: "id"}
	id.Table.Name = m.SQL
	s := sqlStatement{
		Text:    "SELECT p.id FROM jobs j LEFT JOIN people p ON j.owner=p.id",
		Columns: []sqlColumn{id}, tables: map[string]int{"people": 2},
	}
	if _, err := s.result(&sqlMethods{}, m, []model{m}, true); err == nil || !strings.Contains(err.Error(), "distinct SQL alias") || strings.Contains(err.Error(), "sqlc.embed") {
		t.Fatal("expected a projection for a partially mapped table", err)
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
