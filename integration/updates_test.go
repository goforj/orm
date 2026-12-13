package integration_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestUpdatesExplicitValues checks multi-column binding and arithmetic across supported dialects.
func TestUpdatesExplicitValues(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			owner := int64(7)
			rows := []dashboard.Monitor{{Name: "first", Enabled: true, LastStatus: "up", OwnerID: &owner}, {Name: "second", Enabled: true, LastStatus: "up", OwnerID: &owner}}
			if err := q.InsertMany(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			values := map[string]any{"enabled": false, "last_status": "", "owner_id": nil}
			if n, err := q.WhereID(rows[0].ID).Where("enabled = ?", true).Updates(t.Context(), values); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			got, err := q.ByID(t.Context(), rows[0].ID)
			if err != nil || got.Enabled || got.LastStatus != "" || got.OwnerID != nil {
				t.Fatal(got, err)
			}
			if n, err := q.WhereID(rows[0].ID).Where("enabled = ?", true).Updates(t.Context(), map[string]any{"last_status": "missed"}); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereID(rows[1].ID).Updates(t.Context(), map[string]any{"last_status": "counted", "owner_id": orm.Delta(3)}); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if err := q.UpdateByID(t.Context(), rows[1].ID, map[string]any{"owner_id": orm.Delta(-2)}); err != nil {
				t.Fatal(err)
			}
			if _, err := q.WhereID(rows[1].ID).UpdateColumn(t.Context(), "owner_id", orm.Delta(0)); err != nil {
				t.Fatal(err)
			}
			got, err = q.ByID(t.Context(), rows[1].ID)
			if err != nil || got.OwnerID == nil || *got.OwnerID != 8 || got.LastStatus != "counted" || !got.Enabled {
				t.Fatal(got, err)
			}
			if !reflect.DeepEqual(values, map[string]any{"enabled": false, "last_status": "", "owner_id": nil}) {
				t.Fatal("assignment map mutated", values)
			}
			if n, err := q.WhereIDs([]int64{rows[0].ID, rows[1].ID}).Updates(t.Context(), map[string]any{"enabled": true, "owner_id": int64(0)}); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			got, err = q.ByID(t.Context(), rows[0].ID)
			if err != nil || !got.Enabled || got.OwnerID == nil || *got.OwnerID != 0 {
				t.Fatal(got, err)
			}
		})
	}
}

// TestUpdatesGuardrails rejects unsafe scopes and assignments before executing a statement.
func TestUpdatesGuardrails(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	row := dashboard.Monitor{Name: "unchanged", Enabled: true, LastStatus: "up"}
	if err := q.Insert(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	filtered := q.WhereID(row.ID)
	for _, values := range []map[string]any{nil, {}, {"id": 2}, {"missing": 1}, {"name = NULL": "bad"}, {"last_status": "bad", "owner_id": orm.Delta(1), "name": orm.Delta(1)}, {"enabled": orm.Delta(1)}} {
		if n, err := filtered.Updates(t.Context(), values); err == nil || n != 0 {
			t.Fatal(values, n, err)
		}
	}
	for _, unsafe := range []dashboard.MonitorQuery{q, filtered.Limit(1), filtered.Offset(1), filtered.OrderBy("name"), filtered.ForUpdate(), filtered.WithChecks(), filtered.Where("missing = ?", 1)} {
		if n, err := unsafe.Updates(t.Context(), map[string]any{"last_status": "bad"}); err == nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	if err := q.UpdateByID(t.Context(), row.ID, map[string]any{"name": orm.Delta(1)}); err == nil {
		t.Fatal("UpdateByID accepted text arithmetic")
	}
	if _, err := filtered.UpdateColumn(t.Context(), "name", orm.Delta(1)); err == nil {
		t.Fatal("UpdateColumn accepted text arithmetic")
	}
	if _, err := q.Where("owner_id = ?", orm.Delta(1)).Exists(t.Context()); err == nil {
		t.Fatal("arithmetic request accepted as a scalar filter argument")
	}
	got, err := q.ByID(t.Context(), row.ID)
	if err != nil || got.Name != row.Name || got.LastStatus != row.LastStatus || !got.Enabled || got.OwnerID != nil {
		t.Fatal(got, err)
	}
}

// TestUpdatesVisibility retains mandatory predicates and soft-deletion protection.
func TestUpdatesVisibility(t *testing.T) {
	pool, db := catalogDB(t)
	if _, err := pool.Exec("INSERT INTO accounts VALUES(1,1,'visible',2,NULL),(2,2,'hidden',2,NULL),(3,1,'deleted',2,CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	q := catalog.Account{}.Query(db)
	for _, values := range []map[string]any{{"tenant_id": 2}, {"tenant_id": orm.Delta(1)}, {"deleted_at": nil}} {
		if _, err := q.WhereID(1).Updates(t.Context(), values); err == nil {
			t.Fatal("protected assignment accepted", values)
		}
	}
	if _, err := q.OnlyDeleted().WhereID(3).Updates(t.Context(), map[string]any{"name": "bad"}); err == nil {
		t.Fatal("deleted-only write accepted")
	}
	if n, err := q.WhereIDs([]int64{1, 2, 3}).Updates(t.Context(), map[string]any{"name": "updated", "version": orm.Delta(2)}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var hidden, deleted string
	if err := pool.QueryRow("SELECT name FROM accounts WHERE id=2").Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow("SELECT name FROM accounts WHERE id=3").Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	got, err := q.ByID(t.Context(), 1)
	if err != nil || got.Name != "updated" || got.Version != 4 || hidden != "hidden" || deleted != "deleted" {
		t.Fatal(got, hidden, deleted, err)
	}
}

// TestUpdatesHookRollback keeps all assignments inside the operation hook transaction.
func TestUpdatesHookRollback(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	rejected := errors.New("reject update")
	after := 0
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, event orm.Event) error {
		if event.Operation == "update" {
			after++
			if event.Rows != 1 {
				t.Errorf("affected rows: %d", event.Rows)
			}
			return rejected
		}
		return nil
	}}})
	q := dashboard.Monitor{}.Query(db)
	row := dashboard.Monitor{Name: "original", Enabled: true, LastStatus: "up"}
	if err := q.Insert(t.Context(), &row); err != nil {
		t.Fatal(err)
	}
	if n, err := q.WhereID(row.ID).Updates(t.Context(), map[string]any{"enabled": false, "last_status": "changed"}); n != 0 || !errors.Is(err, rejected) {
		t.Fatal(n, err)
	}
	got, err := q.ByID(t.Context(), row.ID)
	if err != nil || !got.Enabled || got.LastStatus != "up" || after != 1 {
		t.Fatal(got, after, err)
	}
}
