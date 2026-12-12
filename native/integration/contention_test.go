package integration_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/integration/catalog"
)

// TestCompetingWriters exercises independent live connections and one winning revision.
func TestCompetingWriters(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			driver, dsn := "sqlite", t.TempDir()+"/writers.sqlite?_pragma=busy_timeout(5000)"
			switch dialect {
			case native.Postgres:
				driver, dsn = "pgx", os.Getenv("ORM_POSTGRES_DSN")
			case native.MySQL:
				driver, dsn = "mysql", os.Getenv("ORM_MYSQL_DSN")
			}
			if dsn == "" {
				t.Skip("requires disposable server")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			pool, err := sql.Open(driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			table := "writers_" + strings.ToLower(rand.Text())
			if _, err := pool.Exec("CREATE TABLE " + table + " (id BIGINT PRIMARY KEY,tenant_id BIGINT NOT NULL,name VARCHAR(80) NOT NULL,version BIGINT NOT NULL,deleted_at TIMESTAMP NULL)"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := pool.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			}()
			if _, err := pool.Exec("INSERT INTO " + table + " VALUES(1,1,'initial',0,NULL)"); err != nil {
				t.Fatal(err)
			}
			db := native.Open(pool, native.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}).Shard("1")
			q := catalog.Account{}.Query(db)
			var group sync.WaitGroup
			results := make(chan error, 8)
			start := make(chan struct{})
			for range cap(results) {
				group.Go(func() {
					<-start
					results <- q.CompareAndSwap(ctx, 1, "version", 0, catalog.AccountNameUpdate{Name: "won"})
				})
			}
			close(start)
			group.Wait()
			close(results)
			wins := 0
			for err := range results {
				if err == nil {
					wins++
				} else if !errors.Is(err, native.ErrConflict) {
					t.Fatal(err)
				}
			}
			if wins != 1 {
				t.Fatal(wins)
			}
			got, err := q.ByID(ctx, 1)
			if err != nil || got.Version != 1 || got.Name != "won" {
				t.Fatal(got, err)
			}
			if err := q.UpdateByID(ctx, 1, map[string]any{"name": "won"}); err != nil {
				t.Fatal(err)
			}
			if err := q.UpdateByID(ctx, 2, map[string]any{"name": "missing"}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			if _, err := q.WhereID(1).Add(ctx, "name", 1); err == nil {
				t.Fatal("text increment")
			}
			if _, err := q.WhereID(1).UpdateColumn(ctx, "tenant_id", 2); err == nil {
				t.Fatal("tenant reassignment")
			}
			if _, err := q.WhereID(1).DeleteWhere(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}
