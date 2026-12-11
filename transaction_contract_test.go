package orm_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// checkTransactions shares a real table across connections to exercise visibility and lock ownership.
func checkTransactions(t *testing.T, db *gorm.DB, table string) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	row := counter{}
	if err := counters(db, table).Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	checkSavepoint(t, ctx, db, table, row.ID)
	checkClaim(t, ctx, db, table, row)
	if db.Dialector.Name() != "sqlite" {
		checkLockedRow(t, ctx, db, table, row.ID)
		checkRepeatableRead(t, ctx, db, table, row.ID)
	}
	checkCanceledStatement(t, ctx, db)
}

// checkSavepoint reads a raw SQL write through the model and verifies inner and outer commit boundaries.
func checkSavepoint(t *testing.T, ctx context.Context, db *gorm.DB, table string, id int64) {
	t.Helper()
	reject := errors.New("reject nested work")
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := counters(tx, table).Where("id = ?", id)
		if _, err := q.UpdateColumn(ctx, "note", "outer"); err != nil {
			return err
		}
		err := tx.Transaction(func(inner *gorm.DB) error {
			if err := inner.Exec("UPDATE "+table+" SET note=? WHERE id=?", "inner", id).Error; err != nil {
				return err
			}
			got, err := counters(inner, table).ByID(ctx, id)
			if err != nil || got.Note == nil || *got.Note != "inner" {
				return fmt.Errorf("nested read: %+v, %v", got, err)
			}
			return reject
		})
		if !errors.Is(err, reject) {
			return fmt.Errorf("savepoint result: %v", err)
		}
		got, err := q.First(ctx)
		if err != nil || got.Note == nil || *got.Note != "outer" {
			return fmt.Errorf("savepoint rollback: %+v, %v", got, err)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := counters(db, table).ByID(ctx, id)
	if err != nil || stored.Note == nil || *stored.Note != "outer" {
		t.Fatal(stored, err)
	}
}

// checkClaim races two writes using the same observed version and verifies exactly one persisted change.
func checkClaim(t *testing.T, ctx context.Context, db *gorm.DB, table string, row counter) {
	t.Helper()
	start := make(chan struct{})
	type outcome struct {
		n   int64
		err error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			n, err := counters(db, table).Where("id = ? AND attempts = ?", row.ID, row.Attempts).
				UpdateColumn(ctx, "attempts", gorm.Expr("attempts + ?", 1))
			results <- outcome{n, err}
		}()
	}
	close(start)
	var winners int64
	for range 2 {
		res := <-results
		if res.err != nil || (res.n != 0 && res.n != 1) {
			t.Fatal(res)
		}
		winners += res.n
	}
	got, err := counters(db, table).ByID(ctx, row.ID)
	if err != nil || winners != 1 || got.Attempts != 1 {
		t.Fatal(winners, got, err)
	}
}

// checkLockedRow proves that a second transaction skips a held row and can claim it after rollback.
func checkLockedRow(t *testing.T, ctx context.Context, db *gorm.DB, table string, id int64) {
	t.Helper()
	first := db.WithContext(ctx).Begin()
	if first.Error != nil {
		t.Fatal(first.Error)
	}
	defer first.Rollback()
	lock := clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}
	if _, err := counters(first.Clauses(lock), table).ByID(ctx, id); err != nil {
		t.Fatal(err)
	}
	claim := func(tx *gorm.DB) error {
		_, err := counters(tx.Clauses(lock), table).ByID(ctx, id)
		return err
	}
	if err := db.WithContext(ctx).Transaction(claim); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("row held by first transaction", err)
	}
	if err := first.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(ctx).Transaction(claim); err != nil {
		t.Fatal("released row", err)
	}
}

// checkRepeatableRead verifies the requested isolation with an independently committed update.
func checkRepeatableRead(t *testing.T, ctx context.Context, db *gorm.DB, table string, id int64) {
	t.Helper()
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := counters(tx, table)
		before, err := q.ByID(ctx, id)
		if err != nil {
			return err
		}
		n, err := counters(db, table).Where("id = ?", id).UpdateColumn(ctx, "attempts", before.Attempts+1)
		if err != nil || n != 1 {
			return fmt.Errorf("independent update affected %d: %v", n, err)
		}
		after, err := q.ByID(ctx, id)
		if err != nil {
			return err
		}
		if after.Attempts != before.Attempts {
			return fmt.Errorf("repeatable read changed from %d to %d", before.Attempts, after.Attempts)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
}

// checkCanceledStatement interrupts a long-running database statement and verifies the pool recovers.
func checkCanceledStatement(t *testing.T, ctx context.Context, db *gorm.DB) {
	t.Helper()
	query := map[string]string{
		"sqlite":   "WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 100000000) SELECT MAX(x) FROM n",
		"postgres": "SELECT 1 FROM pg_sleep(10)",
		"mysql":    "SELECT SLEEP(10)",
	}[db.Dialector.Name()]
	short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	var value int
	start := time.Now()
	var err error
	if db.Dialector.Name() == "sqlite" {
		// The pinned SQLite driver's interrupt handler covers Exec but ends before Rows.Next.
		err = db.WithContext(short).Exec(query).Error
	} else {
		err = db.WithContext(short).Raw(query).Row().Scan(&value)
	}
	if err == nil || !errors.Is(short.Err(), context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatal("statement cancellation", err, short.Err(), time.Since(start))
	}
	if err := db.WithContext(ctx).Raw("SELECT 1").Row().Scan(&value); err != nil || value != 1 {
		t.Fatal("pool recovery", value, err)
	}
}
