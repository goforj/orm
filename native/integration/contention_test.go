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

	"github.com/go-sql-driver/mysql"
	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/integration/catalog"
	"github.com/goforj/orm/native/plugins/dberrors"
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
			checkCompetingCreates(t, ctx, pool, dialect)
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
			if dialect != native.SQLite {
				checkLockOptions(t, ctx, db)
			}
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
			change := catalog.AccountNameUpdate{Name: "won"}
			if err := q.UpdateOne(ctx, 1, change); err != nil {
				t.Fatal("unchanged", err)
			}
			if err := q.Where("version = ?", 0).UpdateOne(ctx, 1, change); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("predicate", err)
			}
			if err := (catalog.Account{}).Query(db.Shard("2")).UpdateOne(ctx, 1, change); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("tenant", err)
			}
			checkWriteHooks(t, pool, dialect, table)
			if err := q.UpdateOne(ctx, 1, catalog.AccountNameUpdate{}); err != nil {
				t.Fatal(err)
			}
			if got, err := q.ByID(ctx, 1); err != nil || got.Name != "" {
				t.Fatal(got, err)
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
			if err := q.UpdateOne(ctx, 1, change); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("deleted", err)
			}
		})
	}
}

// checkWriteHooks makes a before-hook's side effect visible if a failed write commits.
func checkWriteHooks(t *testing.T, pool *sql.DB, dialect native.Dialect, table string) {
	t.Helper()
	var after, observed, routed int
	cfg := native.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}
	cfg.Resolve = func(_ context.Context, r native.Route) (*sql.DB, error) {
		routed++
		if !r.Write || r.Table != "accounts" {
			return nil, errors.New("unexpected read or second route")
		}
		return pool, nil
	}
	cfg.Hooks.Before = func(ctx context.Context, tx native.DB, e native.Event) error {
		if e.Operation != "update" {
			return nil
		}
		_, err := (catalog.Account{}).Query(tx).WhereID(1).Delete(ctx)
		return err
	}
	cfg.Hooks.After = func(_ context.Context, _ native.DB, e native.Event) error {
		if e.Operation == "update" {
			after++
		}
		return nil
	}
	cfg.Hooks.Observe = func(e native.Event, _ time.Duration, err error) {
		if e.Operation == "update" && (errors.Is(err, sql.ErrNoRows) || errors.Is(err, native.ErrConflict)) {
			observed++
		}
	}
	q := catalog.Account{}.Query(native.Open(nil, cfg).Shard("1"))
	ctx := t.Context()
	if err := q.UpdateOne(ctx, 2, catalog.AccountNameUpdate{}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := q.UpdateByID(ctx, 2, map[string]any{"name": "missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := q.CompareAndSwap(ctx, 1, "version", 0, catalog.AccountNameUpdate{}); !errors.Is(err, native.ErrConflict) {
		t.Fatal(err)
	}
	if after != 0 || observed != 3 || routed != 3 {
		t.Fatal(after, observed, routed)
	}
	var n int
	if err := pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE deleted_at IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// checkCompetingCreates requires every successful caller to see the same persisted value.
func checkCompetingCreates(t *testing.T, ctx context.Context, pool *sql.DB, dialect native.Dialect) {
	t.Helper()
	table := "tags_" + strings.ToLower(rand.Text())
	if _, err := pool.ExecContext(ctx, "CREATE TABLE "+table+" (id VARCHAR(40) PRIMARY KEY,tenant_id BIGINT NOT NULL,label VARCHAR(40) NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec("DROP TABLE " + table); err != nil {
			t.Error(err)
		}
	}()
	db := native.Open(pool, native.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}).Shard("1")
	q := catalog.Tag{}.Query(db)
	start := make(chan struct{})
	var group sync.WaitGroup
	winners := make([]catalog.Tag, 6)
	failures := make([]error, len(winners))
	for i := range winners {
		group.Go(func() {
			<-start
			winners[i], failures[i] = q.FindOrCreate(ctx, catalog.Tag{ID: "shared", TenantID: 1, Label: rand.Text()}, "id")
		})
	}
	close(start)
	group.Wait()
	saved, err := q.ByID(ctx, "shared")
	if err != nil || saved.Label == "" {
		t.Fatal(saved, err)
	}
	successes := 0
	for i, got := range winners {
		if failures[i] != nil {
			var collision *mysql.MySQLError
			if dialect == native.MySQL && errors.As(failures[i], &collision) && (collision.Number == 1213 || collision.Number == 1062) {
				continue
			}
			t.Fatal(failures[i])
		}
		if got != saved {
			t.Fatal(got, saved)
		}
		successes++
	}
	if successes == 0 {
		t.Fatal(failures)
	}
}

// checkLockOptions holds a row on one connection while two independent transactions compete.
func checkLockOptions(t *testing.T, ctx context.Context, db native.DB) {
	t.Helper()
	err := db.Transaction(ctx, func(tx native.DB) error {
		q := catalog.Account{}.Query(tx).WhereID(1).ForUpdate()
		if _, err := q.First(ctx); err != nil {
			return err
		}
		if _, err := q.NoWait().SkipLocked().All(ctx); err == nil {
			return errors.New("conflicting lock options")
		}
		if err := db.Transaction(ctx, func(other native.DB) error {
			rows, err := catalog.Account{}.Query(other).WhereID(1).ForUpdate().SkipLocked().All(ctx)
			if err == nil && len(rows) != 0 {
				return errors.New("claimed a locked row")
			}
			return err
		}); err != nil {
			return err
		}
		err := db.Transaction(ctx, func(other native.DB) error {
			_, err := catalog.Account{}.Query(other).WhereID(1).ForUpdate().NoWait().First(ctx)
			return err
		})
		if dberrors.Classify(err) != dberrors.Locked {
			return errors.Join(errors.New("expected lock contention"), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
