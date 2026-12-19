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
	row := ormtest.Insert(t, db, dashboard.Monitor{Name: "edge", Enabled: true})
	if row.ID == 0 {
		t.Fatal("missing generated key")
	}
	q := db.Query[dashboard.Monitor]()
	ormtest.RequireExists(t, q.WhereID(row.ID))
	if got := ormtest.First(t, q.WhereID(row.ID)); got.Name != "edge" {
		t.Fatal(got.Name)
	}
	rollback := errors.New("rollback")
	err := db.Transaction(t.Context(), func(tx orm.DB) error {
		extra := ormtest.Insert(t, tx, dashboard.Monitor{Name: "secondary"})
		ormtest.RequireCount(t, tx.Query[dashboard.Monitor](), 2)
		ormtest.RequireMissing(t, tx.Query[dashboard.Monitor]().WhereID(extra.ID+1))
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if got := ormtest.All(t, q); len(got) != 1 || got[0].ID != row.ID {
		t.Fatal(got)
	}
}
