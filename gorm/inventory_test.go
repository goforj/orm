package orm_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// inventoryItem distinguishes the five feed columns from a locally managed unique label.
type inventoryItem struct {
	ID, DeviceID                      int64
	Name, Label                       string
	State, Speed, MTU, Received, Sent int64
}

// inventoryQuery uses the same fluent API as a generated application.
type inventoryQuery struct {
	orm.Query[inventoryItem, int64, inventoryQuery]
}

// inventory binds an isolated import table with both the requested and competing unique keys.
func inventory(db *gorm.DB, name string) inventoryQuery {
	table := orm.Model(db, name, "id", func(r *inventoryItem) *int64 { return &r.ID })
	orm.Field(table, "device_id", func(r *inventoryItem) *int64 { return &r.DeviceID })
	orm.Field(table, "name", func(r *inventoryItem) *string { return &r.Name })
	orm.Field(table, "label", func(r *inventoryItem) *string { return &r.Label })
	orm.Field(table, "state", func(r *inventoryItem) *int64 { return &r.State })
	orm.Field(table, "speed", func(r *inventoryItem) *int64 { return &r.Speed })
	orm.Field(table, "mtu", func(r *inventoryItem) *int64 { return &r.MTU })
	orm.Field(table, "received", func(r *inventoryItem) *int64 { return &r.Received })
	orm.Field(table, "sent", func(r *inventoryItem) *int64 { return &r.Sent })
	return orm.Start(table, func(q orm.Query[inventoryItem, int64, inventoryQuery]) inventoryQuery { return inventoryQuery{q} })
}

// inventoryBatch seeds repeated names on separate devices so neither conflict column is sufficient by itself.
func inventoryBatch(t testing.TB, d gorm.Dialector) (*gorm.DB, string, []inventoryItem, orm.Conflict) {
	t.Helper()
	db, name := importTable(t, d, `device_id BIGINT NOT NULL, name VARCHAR(64) NOT NULL, label VARCHAR(64) NOT NULL UNIQUE,
 state BIGINT NOT NULL, speed BIGINT NOT NULL, mtu BIGINT NOT NULL, received BIGINT NOT NULL, sent BIGINT NOT NULL,
 UNIQUE(device_id,name)`)
	rows := make([]inventoryItem, 500)
	for i := range rows {
		rows[i] = inventoryItem{DeviceID: int64(i/10 + 1), Name: fmt.Sprint("port", i%10), Label: fmt.Sprint("asset", i), State: 1, Speed: 1000, MTU: 1500, Received: int64(i), Sent: 2 * int64(i)}
	}
	if err := inventory(db, name).InsertDirect(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	return db, name, rows, orm.Conflict{Columns: []string{"device_id", "name"}, Update: []string{"state", "speed", "mtu", "received", "sent"}}
}

// TestInventoryImport protects input order, ownership and rollback at realistic chunk boundaries.
func TestInventoryImport(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "inventory.db")) {
		t.Run(d.Name(), func(t *testing.T) {
			ctx := t.Context()
			db, name, rows, on := inventoryBatch(t, d)
			q := inventory(db, name)
			slices.Reverse(rows)
			for i := range rows {
				rows[i].State = 0
				rows[i].Speed = 100
				rows[i].MTU = 9000
				rows[i].Received++
				rows[i].Sent++
			}
			rows[1] = rows[0]
			rows[1].Sent = 99
			rows[1].Label = "ignored"
			before := slices.Clone(rows)
			if err := q.UpsertMany(ctx, rows, on); err != nil || !slices.Equal(rows, before) {
				t.Fatal(err)
			}
			got, err := q.Where("device_id = ? AND name = ?", 50, "port9").All(ctx)
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			expected := rows[1]
			expected.ID = got[0].ID
			expected.Label = rows[0].Label
			if got[0] != expected {
				t.Fatal(got, expected)
			}
			baseline, err := q.OrderBy("id").All(ctx)
			if err != nil || len(baseline) != 500 {
				t.Fatal(len(baseline), err)
			}
			rows[0].Speed = 20
			rows[1].Speed = 20
			rollback := errors.New("caller rollback")
			err = db.Transaction(func(tx *gorm.DB) error {
				if err := inventory(tx, name).UpsertMany(ctx, rows, on); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatal(err)
			}
			rows[len(rows)-1].Name = "new"
			if err := q.UpsertMany(ctx, rows, on); err == nil {
				t.Fatal("competing unique index accepted")
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if err := q.UpsertMany(canceled, rows, on); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			after, err := q.OrderBy("id").All(ctx)
			if err != nil || !slices.Equal(baseline, after) {
				t.Fatal("partial import", err)
			}
		})
	}
}

// BenchmarkInventoryImport separates changed and unchanged explicit-target reconciliation.
func BenchmarkInventoryImport(b *testing.B) {
	for _, d := range writeDialects(filepath.Join(b.TempDir(), "inventory.db")) {
		for _, mode := range []string{"changed", "unchanged"} {
			b.Run(d.Name()+"/"+mode, func(b *testing.B) {
				db, name, rows, on := inventoryBatch(b, d)
				q := inventory(db, name)
				b.ReportAllocs()
				for b.Loop() {
					if mode == "changed" {
						for i := range rows {
							rows[i].State++
						}
					}
					if err := q.UpsertMany(b.Context(), rows, on); err != nil {
						b.Fatal(err)
					}
				}
				if n, err := q.Where("state = ?", rows[0].State).Count(b.Context()); err != nil || n != int64(len(rows)) {
					b.Fatal(n, err)
				}
			})
		}
	}
}

// TestImportCallbacks ensures that plugin changes stay local to one statement.
func TestImportCallbacks(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "callbacks.db")) {
		if d.Name() != "mysql" {
			continue
		}
		db, table := openImportTable(t, d)
		ctx := t.Context()
		q := items(db, table)
		row := item{Source: "dc", Name: "port1", Label: "managed", Revision: 1}
		on := orm.Conflict{Columns: []string{"source", "name"}, Update: []string{"revision"}}
		if err := q.Upsert(ctx, row, on); err != nil {
			t.Fatal(err)
		}
		var creates, updates, locks int
		if err := db.Callback().Create().Before("gorm:create").Register("test:config", func(tx *gorm.DB) {
			creates++
			if tx.SkipDefaultTransaction != db.SkipDefaultTransaction {
				t.Error("import changed transaction settings")
			}
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Callback().Update().After("gorm:update").Register("test:update", func(tx *gorm.DB) {
			updates++
			tx.Statement.Clauses["WHERE"].Expression.(clause.Where).Exprs[0] = clause.Expr{SQL: "1=0"}
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Callback().Row().After("gorm:row").Register("test:lock", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Clauses["FOR"]; !ok || tx.Statement.Table != table {
				return
			}
			locks++
			if where, ok := tx.Statement.Clauses["WHERE"].Expression.(clause.Where); ok {
				where.Exprs[0] = clause.Expr{SQL: "1=0"}
			}
		}); err != nil {
			t.Fatal(err)
		}
		changed := row
		changed.Revision++
		if err := q.UpsertMany(ctx, []item{row, changed}, on); err != nil {
			t.Fatal(err)
		}
		winner, err := q.FindOrCreate(ctx, row, on.Columns...)
		if err != nil || winner.Revision != 2 || creates != 3 || updates != 2 || locks != 3 {
			t.Fatal(winner, err, creates, updates, locks)
		}
	}
}
