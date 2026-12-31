package integration_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/examples/models"
	"goforj.dev/sqlite"
)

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
