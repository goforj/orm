package orm_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// counter models a shared database counter and a nullable annotation.
type counter struct {
	ID, Attempts int64
	Note         *string
}

// counterQuery exposes the shared API on a table isolated to one test.
type counterQuery struct {
	orm.Query[counter, int64, counterQuery]
}

// counters binds a fresh model query to the supplied pool or transaction.
func counters(db *gorm.DB, name string) counterQuery {
	t := orm.Model(db, name, "id", func(c *counter) *int64 { return &c.ID })
	orm.Field(t, "attempts", func(c *counter) *int64 { return &c.Attempts })
	orm.Field(t, "note", func(c *counter) **string { return &c.Note })
	return orm.Start(t, func(q orm.Query[counter, int64, counterQuery]) counterQuery { return counterQuery{q} })
}

// writeDialects gives each multi-connection test its own SQLite locking mode.
func writeDialects(file string) []gorm.Dialector {
	drivers := []gorm.Dialector{sqlite.Open(file)}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		drivers = append(drivers, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		drivers = append(drivers, mysql.Open(dsn))
	}
	return drivers
}

// TestModelWrites checks generated keys, zero values, missing IDs, scope guards and concurrent increments.
func TestModelWrites(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "counter.db") + "?_pragma=busy_timeout(10000)") {
		t.Run(d.Name(), func(t *testing.T) {
			db, table := openCounterTable(t, d)
			t.Run("returning", func(t *testing.T) { checkReturning(t, d) })
			t.Run("writes", func(t *testing.T) { checkModelWrites(t, db, table) })
			t.Run("transactions", func(t *testing.T) { checkTransactions(t, db, table) })
		})
	}
}

// openCounterTable gives concurrent workers separate connections to the same test table.
func openCounterTable(t *testing.T, d gorm.Dialector) (*gorm.DB, string) {
	t.Helper()
	db, err := gorm.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(4)
	name := fmt.Sprintf("orm_write_%d", time.Now().UnixNano())
	key := map[string]string{"sqlite": "INTEGER PRIMARY KEY", "postgres": "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY", "mysql": "BIGINT AUTO_INCREMENT PRIMARY KEY"}[d.Name()]
	if err := db.Exec("CREATE TABLE " + name + " (id " + key + ", attempts BIGINT NOT NULL, note VARCHAR(64))").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP TABLE " + name).Error; err != nil {
			t.Error(err)
		}
	})
	return db, name
}

// checkModelWrites exercises key-scoped and conditional writes under contention.
func checkModelWrites(t *testing.T, db *gorm.DB, name string) {
	t.Helper()
	ctx := t.Context()
	q := counters(db, name)
	msg := "new"
	row := counter{Attempts: 9, Note: &msg}
	if err := q.Save(ctx, &row); err != nil || row.ID == 0 {
		t.Fatal(row, err)
	}
	idTable := orm.Model(db, name, "id", func(c *counter) *int64 { return &c.ID })
	idQuery := orm.Start(idTable, func(q orm.Query[counter, int64, counterQuery]) counterQuery { return counterQuery{q} })
	if err := idQuery.Save(ctx, &row); err != nil {
		t.Fatal("key-only save", err)
	}
	if err := idQuery.Where("id = ?", row.ID).Save(ctx, &row); err == nil {
		t.Fatal("scoped key-only save")
	}
	row.Attempts = 0
	row.Note = nil
	if err := q.Save(ctx, &row); err != nil {
		t.Fatal(err)
	}
	saved, err := q.ByID(ctx, row.ID)
	if err != nil || saved.Attempts != 0 || saved.Note != nil {
		t.Fatal(saved, err)
	}
	selected := q.WhereID(row.ID)
	if n, err := selected.UpdateColumn(ctx, "note", msg); err != nil || n != 1 {
		t.Fatal("ordinary value", n, err)
	}
	if n, err := selected.UpdateColumn(ctx, "note", nil); err != nil || n != 1 {
		t.Fatal("NULL assignment", n, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := selected.DeleteWhere(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := selected.UpdateColumn(canceled, "note", msg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := q.Save(canceled, &row); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range workers {
		wg.Go(func() {
			<-start
			for _, delta := range []int64{2, -1, 2, 1} {
				n, err := selected.Add(ctx, "attempts", delta)
				if err != nil || n != 1 {
					t.Errorf("increment: %d, %v", n, err)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	saved, err = q.ByID(ctx, row.ID)
	if err != nil || saved.Attempts != workers*4 {
		t.Fatal(saved, err)
	}
	for _, bad := range []counterQuery{q, q.Where(" "), selected.Limit(1), selected.Offset(1), selected.OrderBy("id"), selected.With(nil)} {
		if _, err := bad.Add(ctx, "attempts", 1); err == nil {
			t.Fatal("accepted invalid counter scope")
		}
		if _, err := bad.DeleteWhere(ctx); err == nil {
			t.Fatal("accepted invalid delete scope")
		}
		if _, err := bad.UpdateColumn(ctx, "attempts", 2); err == nil {
			t.Fatal("accepted invalid update scope")
		}
	}
	for _, col := range []string{"id", "missing"} {
		if _, err := selected.UpdateColumn(ctx, col, 0); err == nil {
			t.Fatal("accepted column", col)
		}
	}
	for _, column := range []string{"note", "id", "unknown", "attempts + 1"} {
		if _, err := selected.Add(ctx, column, 1); err == nil {
			t.Fatal("accepted invalid counter", column)
		}
	}
	for _, want := range []int64{1, 0} {
		if n, err := selected.Where("attempts = ?", workers*4).Add(ctx, "attempts", 1); err != nil || n != want {
			t.Fatal("stale revision", n, err)
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		scoped := counters(tx, name).WhereIDs([]int64{row.ID, row.ID})
		if n, err := scoped.Add(ctx, "attempts", -1); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if pending, err := scoped.First(ctx); err != nil || pending.Attempts != workers*4 {
			t.Fatal(pending, err)
		}
		return gorm.ErrInvalidTransaction
	}); err != gorm.ErrInvalidTransaction {
		t.Fatal(err)
	}
	if after, err := selected.First(ctx); err != nil || after.Attempts != workers*4+1 {
		t.Fatal("rollback", after, err)
	}
	if err := q.Save(ctx, nil); err == nil {
		t.Fatal("accepted nil record")
	}
	if err := selected.Save(ctx, &row); err == nil {
		t.Fatal("accepted scoped save")
	}
	for _, want := range []int64{1, 0} {
		if n, err := selected.DeleteWhere(ctx); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	if err := q.Save(ctx, &row); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing save", err)
	}
	if err := idQuery.Save(ctx, &row); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing key-only record", err)
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestScopedLookup keeps inherited and grouped conditions on both reads and writes.
func TestScopedLookup(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "lookup.db")) {
		t.Run(d.Name(), func(t *testing.T) {
			db, table := openCounterTable(t, d)
			ctx := t.Context()
			all := counters(db, table)
			rows := []counter{{Attempts: 1}, {Attempts: 2}, {Attempts: 3}}
			if err := all.InsertMany(ctx, rows); err != nil {
				t.Fatal(err)
			}
			scoped := counters(db.Where("attempts > ?", 1), table).
				Where("attempts = ? OR attempts = ?", 1, 2).
				Where("note IS NULL")
			for _, i := range []int{0, 2} {
				if _, err := scoped.ByID(ctx, rows[i].ID); !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatal("escaped filters", i, err)
				}
			}
			if got, err := scoped.ByID(ctx, rows[1].ID); err != nil || got != rows[1] {
				t.Fatal(got, err)
			}
			if n, err := scoped.Add(ctx, "attempts", 10); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			rows[1].Attempts += 10
			got, err := all.All(ctx)
			if err != nil || !slices.Equal(got, rows) {
				t.Fatal(got, err)
			}
		})
	}
}

// TestFilteredByIDs checks tenant and model predicates on both sides of the largest key batch.
func TestFilteredByIDs(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "filtered.db")) {
		t.Run(d.Name(), func(t *testing.T) {
			db, name := openCounterTable(t, d)
			ctx := t.Context()
			rows := []counter{{Attempts: 1}, {Attempts: 2}, {Attempts: 3}, {Attempts: 4}}
			if err := counters(db, name).InsertMany(ctx, rows); err != nil {
				t.Fatal(err)
			}
			scoped := counters(db.Where("attempts > ?", 1), name).Where("attempts = ? OR attempts = ? OR attempts = ?", 1, 2, 4)
			ids := []int64{rows[0].ID, rows[1].ID}
			for i := int64(1); i <= 2048; i++ {
				ids = append(ids, -i)
			}
			ids = append(ids, rows[2].ID, rows[3].ID, rows[1].ID)
			got, err := scoped.ByIDs(ctx, ids)
			if err != nil || len(got) != 2 || got[rows[1].ID] == nil || got[rows[3].ID] == nil {
				t.Fatal(got, err)
			}
			if got, err := scoped.ByIDs(ctx, nil); err != nil || len(got) != 0 {
				t.Fatal(got, err)
			}
			if d.Name() == "sqlite" {
				values := make([]int64, 32766-32)
				values[0] = 2
				matched, err := counters(db, name).WhereIn("attempts", values).ByIDs(ctx, ids[:64])
				if err != nil || len(matched) != 1 || matched[rows[1].ID] == nil {
					t.Fatal(matched, err)
				}
				excluded, err := counters(db, name).WhereNotIn("attempts", values).ByIDs(ctx, ids[:64])
				if err != nil || len(excluded) != 1 || excluded[rows[0].ID] == nil {
					t.Fatal(excluded, err)
				}
			}
			if err := scoped.Delete(ctx, rows[1].ID); err == nil {
				t.Fatal("filtered key write")
			}
			for _, q := range []counterQuery{scoped.Limit(1), scoped.OrderBy("id"), scoped.WhereIn("missing", []int{1})} {
				for _, keys := range [][]int64{nil, ids} {
					if got, err := q.ByIDs(ctx, keys); err == nil || got != nil {
						t.Fatal("invalid lookup", got, err)
					}
				}
			}
		})
	}
}
