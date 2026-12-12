package orm

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestBatchStatement checks the database/sql adapter independently of MySQL server counters.
func TestBatchStatement(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if prepareMySQLBatch(db) != nil {
		t.Fatal("wrapped a non-transaction pool")
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if prepareMySQLBatch(tx.Session(&gorm.Session{PrepareStmt: true})) != nil {
		t.Fatal("replaced the application's prepared session")
	}
	b := prepareMySQLBatch(tx)
	defer b.close()
	if got, err := b.GetDBConn(); err != nil || got != pool {
		t.Fatal("lost underlying pool", err)
	}
	ctx := t.Context()
	if _, err := b.ExecContext(ctx, "CREATE TABLE entries (id INTEGER PRIMARY KEY, value INTEGER UNIQUE)"); err != nil {
		t.Fatal(err)
	}
	const insert = "INSERT INTO entries (value) VALUES (?)"
	if _, err := b.ExecContext(ctx, insert, 1); err != nil {
		t.Fatal(err)
	}
	if b.insert.stmt == nil {
		t.Fatal("expected prepared insert")
	}
	if _, err := b.ExecContext(ctx, "INSERT INTO entries (value) VALUES (? + 1)", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ExecContext(ctx, insert, 2); err == nil {
		t.Fatal("lost uniqueness error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.ExecContext(canceled, insert, 3); !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation", err)
	}
	// A prepare failure can fall back to the driver's ordinary execution without retrying a write.
	fallback := prepareMySQLBatch(tx)
	defer fallback.close()
	if _, err := fallback.ExecContext(canceled, insert, 3); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := fallback.ExecContext(ctx, insert, 3); err != nil {
		t.Fatal(err)
	}
	if fallback.insert.stmt != nil {
		t.Fatal("retried preparation")
	}
	const update = "UPDATE entries SET value=value+? WHERE id=?"
	if _, err := b.ExecContext(ctx, update, 10, 1); err != nil {
		t.Fatal(err)
	}
	b.update = new(mysqlStatement)
	if _, err := b.ExecContext(ctx, update, 10, 2); err != nil || b.update.stmt == nil {
		t.Fatal(err)
	}
	if _, err := b.ExecContext(ctx, "UPDATE entries SET value=? WHERE id=?", 99, 3); err != nil {
		t.Fatal(err)
	}
	b.lookup = new(mysqlStatement)
	const read = "SELECT 1 FROM entries WHERE id=?"
	rows, err := b.QueryContext(ctx, read, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if b.lookup.query != "" {
		t.Fatal("ordinary read occupied the locking lookup")
	}
	if _, err := b.QueryContext(canceled, read+" FOR UPDATE", 1); !errors.Is(err, context.Canceled) {
		t.Fatal("lost lookup cancellation", err)
	}
	b.close()
	if _, err := b.update.stmt.ExecContext(ctx, 1, 1); err == nil {
		t.Fatal("update statement still open")
	}
	var sum int
	if err := tx.Table("entries").Select("SUM(value)").Row().Scan(&sum); err != nil || sum != 122 {
		t.Fatal(sum, err)
	}
	var count int64
	if err := tx.Table("entries").Count(&count).Error; err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

// TestBatchParameterBudget checks both caps at the point where wide models need fewer rows.
func TestBatchParameterBudget(t *testing.T) {
	for width, want := range map[int]int{0: 128, 1: 128, 255: 128, 256: 127, 512: 63, 32766: 1} {
		if got := batchSize(width); got != want || got*width > 32766 {
			t.Errorf("width %d: got %d rows, want %d", width, got, want)
		}
	}
}

// TestImportBackoff checks elapsed retry bounds and cancellation using a virtual clock.
func TestImportBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, attempt := range []int{1, 2} {
			start := time.Now()
			if err := waitForImportRetry(t.Context(), attempt); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(start); elapsed < time.Millisecond || elapsed > time.Duration(attempt)*12*time.Millisecond {
				t.Fatal(attempt, elapsed)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- waitForImportRetry(ctx, 1) }()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
