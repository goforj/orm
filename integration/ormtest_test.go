package integration_test

import (
	"errors"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/ormtest"
)

// TestORMTest verifies generated key propagation, filtered queries and transaction isolation.
func TestORMTest(t *testing.T) {
	db := orm.Open(tagTables(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	// readme:begin fixtures
	row := ormtest.Insert(t, db, dashboard.Monitor{Name: "edge", Enabled: true})
	q := db.Query[dashboard.Monitor]()
	ormtest.RequireExists(t, q.WhereID(row.ID))
	got := ormtest.First(t, q.WhereID(row.ID))
	if got.Name != row.Name {
		t.Fatalf("name = %q, want %q", got.Name, row.Name)
	}
	// readme:end fixtures
	if row.ID == 0 {
		t.Fatal("missing generated key")
	}
	var extra dashboard.Monitor
	rollback := errors.New("rollback")
	err := db.Transaction(t.Context(), func(tx orm.DB) error {
		extra = ormtest.Insert(t, tx, dashboard.Monitor{Name: "secondary"})
		ormtest.RequireCount(t, tx.Query[dashboard.Monitor](), 2)
		ormtest.RequireExists(t, tx.Query[dashboard.Monitor]().WhereID(extra.ID))
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	ormtest.RequireMissing(t, q.WhereID(extra.ID))
	if got := ormtest.All(t, q); len(got) != 1 || got[0].ID != row.ID {
		t.Fatal(got)
	}
}
