package orm

import (
	"database/sql"
	"strings"
	"testing"
)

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
