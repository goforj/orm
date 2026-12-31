package orm

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestNamedQueryState keeps a new builder option from being silently dropped
// when a developer switches to handwritten SQL on the same model.
func TestNamedQueryState(t *testing.T) {
	query := reflect.TypeFor[Query[int]]()
	for i := range query.NumField() {
		switch name := query.Field(i).Name; name {
		case "db", "model", "plans", "err": // Session, binding and prior error travel with the query.
		case "prefix", "filters", "single", "loads", "order", "offset", "hint", "limit", "rules", "lock", "deletedOnly", "distinct", "mysqlBatch", "appendOnly", "wait":
			// TestNamedQueryDiagnostics exercises the rejected state.
		default:
			t.Errorf("decide how checkNamedQuery handles Query.%s and test it", name)
		}
	}
}

// TestNamedQueryDiagnostics keeps the rejected clause visible even when no SQL runs.
func TestNamedQueryDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		query Query[int]
		want  string
	}{
		{Query[int]{prefix: &filterBlock{}}, "filters"},
		{Query[int]{filters: []predicate{{}}}, "filters"},
		{Query[int]{single: equalityFilter{column: "id"}}, "filters"},
		{Query[int]{loads: []Load[int]{nil}}, "relationship loads"},
		{Query[int]{order: "id"}, "sorting"},
		{Query[int]{limit: 0}, "pagination"},
		{Query[int]{limit: -1, offset: 2}, "pagination"},
		{Query[int]{limit: -1, hint: 10}, "pagination"},
		{Query[int]{limit: -1, lock: true}, "row locks"},
		{Query[int]{limit: -1, wait: 1}, "row locks"},
		{Query[int]{limit: -1, rules: []Constraint{{}}}, "visibility rules"},
		{Query[int]{limit: -1, deletedOnly: true}, "visibility rules"},
		{Query[int]{limit: -1, distinct: true}, "DISTINCT"},
		{Query[int]{limit: -1, mysqlBatch: true}, "write options"},
		{Query[int]{limit: -1, appendOnly: true}, "write options"},
	} {
		err := checkNamedQuery(tc.query)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "fresh model query") {
			t.Errorf("want guidance for %s, got %v", tc.want, err)
		}
	}
	prior := errors.New("invalid column")
	if err := checkNamedQuery(Query[int]{err: prior}); err != prior {
		t.Fatalf("builder error replaced by %v", err)
	}
}

// TestSQLVariantSelection keeps unlisted engines outside the execution path.
func TestSQLVariantSelection(t *testing.T) {
	for _, driver := range []Dialect{SQLite, MySQL, Postgres} {
		stmt := SQLStatement{DB: Open(new(sql.DB), Config{Dialect: driver}), Dialect: SQLite, Text: "SELECT ?1"}
		stmt.UseDialect(MySQL, "SELECT ?")
		if driver == MySQL {
			if stmt.Dialect != MySQL || stmt.Text != "SELECT ?" {
				t.Fatal(stmt.Text)
			}
		} else if stmt.Dialect != SQLite || stmt.Text != "SELECT ?1" {
			t.Fatal(driver, stmt.Text)
		}
		if driver == Postgres {
			if _, err := stmt.Exec(t.Context()); err == nil || !strings.Contains(err.Error(), "generated for sqlite") {
				t.Fatal(err)
			}
		}
	}
}
