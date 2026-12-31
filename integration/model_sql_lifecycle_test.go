package integration_test

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/examples/models"
	"goforj.dev/sqlite"
)

// TestModelSQLDebug verifies that diagnostics survive binding without changing the parent query.
func TestModelSQLDebug(t *testing.T) {
	pool, _ := modelSQLFixture(t)
	var log bytes.Buffer
	logger := orm.NewConsoleLogger(&log)
	logger.SlowOnly = true
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: logger})
	accounts := db.Query[models.Account]()
	query := accounts.Debug().Tagged(7, "gold")
	if log.Len() != 0 {
		t.Fatal("logged a statement before execution")
	}
	rows, err := query.All(t.Context())
	if err != nil || len(rows) != 1 || !strings.Contains(log.String(), "memberships") {
		t.Fatal(rows, err, log.String())
	}
	log.Reset()
	if _, err := accounts.Tagged(7, "gold").First(t.Context()); err != nil || log.Len() != 0 {
		t.Fatal("debug setting leaked to the parent", err, log.String())
	}
}

// TestModelSQLScopedReads keeps deferred statements inside the callback that owns their connection.
func TestModelSQLScopedReads(t *testing.T) {
	_, db := modelSQLFixture(t)
	ctx := t.Context()
	var read models.AccountTaggedQuery
	bind := func(scope orm.DB) error {
		read = scope.Query[models.Account]().Tagged(7, "gold")
		_, err := read.First(ctx)
		return err
	}
	if err := db.Prepared(2, bind); err != nil {
		t.Fatal(err)
	}
	if _, err := read.All(ctx); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("expired prepared scope: %v", err)
	}
	if err := db.Transaction(ctx, func(outer orm.DB) error {
		parent := outer.Query[models.Account]().Tagged(7, "gold")
		if err := outer.Transaction(ctx, bind); err != nil {
			return err
		}
		if _, err := read.First(ctx); !errors.Is(err, sql.ErrTxDone) {
			t.Errorf("expired savepoint: %v", err)
		}
		_, err := parent.First(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestModelSQLTransactionLifetime keeps deferred reads on the transaction
// they captured, including after the callback returns the connection.
func TestModelSQLTransactionLifetime(t *testing.T) {
	_, db := modelSQLFixture(t)
	ctx := t.Context()
	var query models.AccountTaggedQuery
	if err := db.Transaction(ctx, func(tx orm.DB) error {
		query = tx.Query[models.Account]().Tagged(7, "gold")
		_, err := query.First(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := query.All(ctx); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("expired query: %v", err)
	}
}

// TestModelSQLConcurrentReuse prevents First and All from sharing a scan
// buffer or changing the result limit of another call on the same query.
func TestModelSQLConcurrentReuse(t *testing.T) {
	// A file lets each pool connection read the fixture independently.
	pool, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	if _, err := pool.Exec(schema + `
		INSERT INTO accounts(id,tenant_id,name) VALUES (1,7,'Acme'),(3,7,'Elm');
		INSERT INTO tags(id,tenant_id,label) VALUES ('first',7,'gold');
		INSERT INTO memberships VALUES (1,'first'),(3,'first');`); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	start := make(chan struct{})
	query := db.Query[models.Account]().Tagged(7, "gold")
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			<-start
			for range 4 {
				first, err := query.First(t.Context())
				if err != nil || first.ID != 1 {
					t.Errorf("First: %v, %v", first, err)
					return
				}
				all, err := query.All(t.Context())
				if err != nil || len(all) != 2 || all[0] != first || all[1].ID != 3 {
					t.Errorf("All: %v, %v", all, err)
					return
				}
				all[0].ID = 0
			}
		})
	}
	close(start)
	readers.Wait()
}
