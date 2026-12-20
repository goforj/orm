package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestSavepointOwnership checks explicit nesting and the implicit savepoint around a hook.
// A successful parent delete must never disappear when the child rolls back.
func TestSavepointOwnership(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(name, enabled) VALUES ('keep', true), ('remove', true)"); err != nil {
			t.Fatal(err)
		}
		model := dashboard.Monitor{}
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		abort := errors.New("reject child")
		check := func(parent orm.DB) error {
			done := make(chan error, 1)
			go func() {
				_, err := model.Query(parent).Where("name = ?", "keep").Delete(ctx)
				done <- err
			}()
			if err := <-done; !errors.Is(err, orm.ErrTxBusy) {
				return fmt.Errorf("overlapping delete returned %v", err)
			}
			return abort
		}
		var expired orm.DB
		err := db.Transaction(ctx, func(parent orm.DB) error {
			err := parent.Transaction(ctx, func(child orm.DB) error {
				expired = child
				if _, err := model.Query(child).Where("name = ?", "keep").Delete(ctx); err != nil {
					return err
				}
				return check(parent)
			})
			if err != abort {
				return fmt.Errorf("nested rollback returned %v", err)
			}
			if _, err := model.Query(expired).Count(ctx); !errors.Is(err, sql.ErrTxDone) {
				return fmt.Errorf("expired child returned %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		var parent, rebound orm.DB
		hooked := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{
			Before: func(_ context.Context, _ orm.DB, event orm.Event) error {
				if event.Operation == "create" {
					if err := check(rebound); err != abort {
						return fmt.Errorf("second binding: %w", err)
					}
					return check(parent)
				}
				return nil
			},
		}})
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		parent = hooked.BindTx(tx)
		rebound = db.BindTx(tx)
		if err := model.Query(parent).Insert(ctx, &dashboard.Monitor{Name: "reject"}); err != abort {
			t.Fatalf("hook rollback returned %v", err)
		}
		if n, err := model.Query(parent).Where("name = ?", "remove").Delete(ctx); n != 1 || err != nil {
			t.Fatalf("retry deleted %d rows, %v", n, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		var count int
		var survivor string
		if err := pool.QueryRow("SELECT COUNT(*), MIN(name) FROM monitors").Scan(&count, &survivor); err != nil || count != 1 || survivor != "keep" {
			t.Fatalf("survivors %d, %q, %v", count, survivor, err)
		}
	})
}
