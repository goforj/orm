package orm_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// checkDirectInsert exercises full chunks and a short tail on the same drivers as callback-based inserts.
func checkDirectInsert(t *testing.T, db *gorm.DB, key string, callbacks *int) {
	t.Helper()
	ctx := t.Context()
	q := uptime.Check{}.Query(db)
	rows := make([]uptime.Check, 2051)
	for i := range rows {
		rows[i] = uptime.Check{MonitorID: int64(i + 1), Status: fmt.Sprintf("direct-%d", i)}
	}
	rows[0].Status = "direct-'?, $1; --"
	*callbacks = 0
	if err := q.InsertDirect(ctx, rows); err != nil || *callbacks != 0 {
		t.Fatal(err, *callbacks)
	}
	got, err := q.Where("status LIKE ?", "direct-%").OrderBy("monitor_id").All(ctx)
	if err != nil || len(got) != len(rows) {
		t.Fatal(err, len(got))
	}
	for i, r := range got {
		if r.ID == 0 || rows[i].ID != 0 || rows[i].MonitorID != r.MonitorID || rows[i].Status != r.Status {
			t.Fatal(i, r, rows[i])
		}
	}
	if db.Name() == "postgres" {
		if err := q.InsertDirect(ctx, []uptime.Check{{Status: "direct-suppression"}, {Status: "skipped"}}); err == nil {
			t.Fatal("trigger suppression succeeded")
		}
		if ok, err := q.Where("status = ?", "direct-suppression").Exists(ctx); err != nil || ok {
			t.Fatal(ok, err)
		}
	}
	for i := range rows {
		rows[i].Status = fmt.Sprintf("undo-%d", i)
	}
	rows[len(rows)-1].Status = rows[0].Status
	if err := db.Transaction(func(tx *gorm.DB) error {
		inTx := uptime.Check{}.Query(tx)
		if err := inTx.InsertDirect(ctx, []uptime.Check{{Status: "undo-prior"}}); err != nil {
			return err
		}
		if err := inTx.InsertDirect(ctx, rows); err == nil {
			return errors.New("accepted duplicate in last batch")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err = q.Where("status LIKE ?", "undo-%").All(ctx)
	if err != nil || len(got) != 1 || got[0].Status != "undo-prior" {
		t.Fatal(len(got), err)
	}
	type entry struct{ ID int64 }
	if err := db.Exec("CREATE TEMPORARY TABLE direct_defaults (id " + key + ")").Error; err != nil {
		t.Fatal(err)
	}
	entries := orm.Model(db, "direct_defaults", "id", func(r *entry) *int64 { return &r.ID })
	if err := entries.InsertDirect(ctx, make([]entry, 3)); err != nil {
		t.Fatal(err)
	}
	if n, err := entries.Count(ctx); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

// directDatabase keeps each mapping test on one SQLite connection.
func directDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(1)
	return db
}

// TestDirectColumns covers assigned keys, nullable values, reserved names and database-owned columns.
func TestDirectColumns(t *testing.T) {
	db := directDatabase(t)
	ctx := t.Context()
	if err := db.Exec(`CREATE TABLE "order" ("key" TEXT PRIMARY KEY, "select" BLOB, n INTEGER GENERATED ALWAYS AS (length("select")), deleted DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	type item struct {
		Key     string
		Data    []byte
		N       *int64
		Deleted orm.DeletedAt
	}
	items := orm.Model(db, "order", "key", func(r *item) *string { return &r.Key })
	orm.Field(items, "select", func(r *item) *[]byte { return &r.Data })
	orm.GeneratedField(items, "n", func(r *item) **int64 { return &r.N })
	orm.SoftDeleteField(items, "deleted", func(r *item) *orm.DeletedAt { return &r.Deleted })
	now := time.Now()
	if err := items.InsertDirect(ctx, []item{{Key: "a", Data: []byte{0, 255}, Deleted: &now}, {Key: "b"}}); err != nil {
		t.Fatal(err)
	}
	got, err := items.All(ctx)
	if err != nil || len(got) != 2 || got[0].N == nil || *got[0].N != 2 || got[0].Deleted != nil || got[1].N != nil || got[1].Data != nil {
		t.Fatal(got, err)
	}
	if err := items.InsertDirect(ctx, []item{{}}); err == nil {
		t.Fatal("empty assigned key")
	}
	if err := db.Exec("CREATE TABLE pairs (a INTEGER,b INTEGER,label TEXT, PRIMARY KEY(a,b))").Error; err != nil {
		t.Fatal(err)
	}
	type pair struct {
		A, B  int
		Label string
	}
	pairs := orm.CompositeModel(db, "pairs", func(r *pair) [2]int { return [2]int{r.A, r.B} }, func(k [2]int) []any { return []any{k[0], k[1]} }, "a", "b")
	orm.Field(pairs, "a", func(r *pair) *int { return &r.A })
	orm.Field(pairs, "label", func(r *pair) *string { return &r.Label })
	if err := pairs.InsertDirect(ctx, []pair{{1, 2, "first"}, {1, 3, "second"}}); err != nil {
		t.Fatal(err)
	}
	var label string
	if err := db.Raw("SELECT label FROM pairs WHERE a=1 AND b=3").Row().Scan(&label); err != nil || label != "second" {
		t.Fatal(label, err)
	}
}

// TestDirectOptions prevents accidental writes through dry runs and partial selections.
func TestDirectOptions(t *testing.T) {
	db := directDatabase(t)
	ctx := t.Context()
	c := uptime.Check{}
	q := c.Query(db)
	if err := q.InsertDirect(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertDirect(ctx, []uptime.Check{{}, {ID: 1}}); err == nil || !strings.Contains(err.Error(), "row 1") {
		t.Fatal(err)
	}
	if err := q.WhereID(1).InsertDirect(ctx, []uptime.Check{{}}); err == nil || !strings.Contains(err.Error(), "unfiltered") {
		t.Fatal(err)
	}
	for _, source := range []*gorm.DB{db.Session(&gorm.Session{DryRun: true}), db.Select("status"), db.Omit("status"), db.Clauses(clause.OnConflict{DoNothing: true})} {
		if err := c.Query(source).InsertDirect(ctx, []uptime.Check{{}}); err == nil || !strings.Contains(err.Error(), "live connection") {
			t.Fatal(err)
		}
	}
}

// directTx injects faults after the driver has already applied a write.
type directTx struct {
	*sql.Tx
	after func(sql.Result) sql.Result
}

// ExecContext limits injection to INSERT so transaction control still reaches SQLite.
func (tx directTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	result, err := tx.Tx.ExecContext(ctx, q, args...)
	if err == nil && strings.HasPrefix(q, "INSERT") {
		result = tx.after(result)
	}
	return result, err
}

// missingCount simulates a driver unable to verify the number of accepted records.
type missingCount struct{ sql.Result }

// RowsAffected identifies the driver error so callers can distinguish it from a partial write.
func (missingCount) RowsAffected() (int64, error) { return 0, sql.ErrNoRows }

// TestDirectRollback proves cancellation and result errors roll back inside a live transaction.
func TestDirectRollback(t *testing.T) {
	db := directDatabase(t)
	if err := db.Exec("CREATE TABLE checks (id INTEGER PRIMARY KEY,monitor_id INTEGER,status TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{context.Canceled, sql.ErrNoRows} {
		ctx, cancel := context.WithCancel(t.Context())
		err := db.Transaction(func(tx *gorm.DB) error {
			scoped := tx.Session(&gorm.Session{Initialized: true})
			scoped.Statement.ConnPool = directTx{tx.Statement.ConnPool.(*sql.Tx), func(result sql.Result) sql.Result {
				if failure == context.Canceled {
					cancel()
					return result
				}
				return missingCount{result}
			}}
			if err := (uptime.Check{}).Query(scoped).InsertDirect(ctx, []uptime.Check{{Status: "late"}}); !errors.Is(err, failure) {
				return fmt.Errorf("expected %v, got %v", failure, err)
			}
			return nil
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if n, err := (uptime.Check{}).Query(db).Count(t.Context()); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
}
