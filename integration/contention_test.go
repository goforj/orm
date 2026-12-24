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
	"goforj.dev/orm"
	"goforj.dev/orm/integration/catalog"
	"goforj.dev/orm/plugins/dberrors"
	"goforj.dev/sqlite"
)

// TestCompetingWriters exercises independent live connections and one winning revision.
func TestCompetingWriters(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			pool := writerPool(t, dialect)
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
			db := orm.Open(pool, orm.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}).Shard("1")
			q := catalog.Account{}.Query(db)
			if dialect != orm.SQLite {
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
				} else if !errors.Is(err, orm.ErrConflict) {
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
func checkWriteHooks(t *testing.T, pool *sql.DB, dialect orm.Dialect, table string) {
	t.Helper()
	var after, observed, routed int
	cfg := orm.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}
	cfg.Resolve = func(_ context.Context, r orm.Route) (*sql.DB, error) {
		routed++
		if !r.Write || r.Table != "accounts" {
			return nil, errors.New("unexpected read or second route")
		}
		return pool, nil
	}
	cfg.Hooks.Before = func(ctx context.Context, tx orm.DB, e orm.Event) error {
		if e.Operation != "update" {
			return nil
		}
		_, err := (catalog.Account{}).Query(tx).WhereID(1).Delete(ctx)
		return err
	}
	cfg.Hooks.After = func(_ context.Context, _ orm.DB, e orm.Event) error {
		if e.Operation == "update" {
			after++
		}
		return nil
	}
	cfg.Hooks.Observe = func(e orm.Event, _ time.Duration, err error) {
		if e.Operation == "update" && (errors.Is(err, sql.ErrNoRows) || errors.Is(err, orm.ErrConflict)) {
			observed++
		}
	}
	q := catalog.Account{}.Query(orm.Open(nil, cfg).Shard("1"))
	ctx := t.Context()
	if err := q.UpdateOne(ctx, 2, catalog.AccountNameUpdate{}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := q.UpdateByID(ctx, 2, map[string]any{"name": "missing"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := q.CompareAndSwap(ctx, 1, "version", 0, catalog.AccountNameUpdate{}); !errors.Is(err, orm.ErrConflict) {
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
func checkCompetingCreates(t *testing.T, ctx context.Context, pool *sql.DB, dialect orm.Dialect) {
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
	db := orm.Open(pool, orm.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }, Policy: tenantPolicy}).Shard("1")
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
			if dialect == orm.MySQL && errors.As(failures[i], &collision) && (collision.Number == 1213 || collision.Number == 1062) {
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
	checkBatchWriters(t, ctx, pool, dialect, table)
}

// checkBatchWriters races complete batches so that mixed winners reveal a broken transaction boundary.
func checkBatchWriters(t testing.TB, ctx context.Context, pool *sql.DB, dialect orm.Dialect, table string) {
	t.Helper()
	db := orm.Open(pool, orm.Config{Dialect: dialect, Table: func(string, string) (string, error) { return table, nil }})
	q := catalog.Tag{}.Query(db).MySQLBatchConflicts()
	for _, replace := range []bool{false, true} {
		start := make(chan struct{})
		errs := make(chan error, 4)
		for range cap(errs) {
			go func() {
				label := rand.Text()
				rows := []catalog.Tag{{ID: "batchA", Label: label}, {ID: "batchB", Label: label}}
				<-start
				if replace {
					errs <- q.UpsertMany(ctx, rows, "id", "label")
				} else {
					errs <- q.InsertOrIgnore(ctx, rows)
				}
			}()
		}
		close(start)
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
		rows, err := (catalog.Tag{}).Query(db).WhereIn("id", []string{"batchA", "batchB"}).All(ctx)
		if err != nil || len(rows) != 2 || rows[0].Label == "" || rows[0].Label != rows[1].Label {
			t.Fatal(rows, err)
		}
	}
}

// checkLockOptions holds a row on one connection while two independent transactions compete.
func checkLockOptions(t *testing.T, ctx context.Context, db orm.DB) {
	t.Helper()
	err := db.Transaction(ctx, func(tx orm.DB) error {
		q := catalog.Account{}.Query(tx).WhereID(1).ForUpdate()
		if _, err := q.First(ctx); err != nil {
			return err
		}
		if _, err := q.NoWait().SkipLocked().All(ctx); err == nil {
			return errors.New("conflicting lock options")
		}
		if err := db.Transaction(ctx, func(other orm.DB) error {
			rows, err := catalog.Account{}.Query(other).WhereID(1).ForUpdate().SkipLocked().All(ctx)
			if err == nil && len(rows) != 0 {
				return errors.New("claimed a locked row")
			}
			return err
		}); err != nil {
			return err
		}
		err := db.Transaction(ctx, func(other orm.DB) error {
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

// TestMySQLConflictTriggers protects callback order on servers that count matched rows.
func TestMySQLConflictTriggers(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable server")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ClientFoundRows = true
	pool, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	ctx := t.Context()
	table := "triggers_" + strings.ToLower(rand.Text())
	if _, err := pool.Exec("CREATE TABLE " + table + " (id VARCHAR(40) PRIMARY KEY, tenant_id BIGINT, label VARCHAR(40))"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec("DROP TABLE " + table)
	for _, stmt := range []string{
		"SET @inserted=0,@updated=0",
		"CREATE TRIGGER " + table + "_i BEFORE INSERT ON " + table + " FOR EACH ROW SET @inserted=@inserted+1",
		"CREATE TRIGGER " + table + "_u BEFORE UPDATE ON " + table + " FOR EACH ROW SET @updated=@updated+1",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	db := orm.Open(pool, orm.Config{Dialect: orm.MySQL, Table: func(string, string) (string, error) { return table, nil }, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error { count = e.Rows; return nil }}})
	q := catalog.Tag{}.Query(db)
	rows := []catalog.Tag{{ID: "x", Label: "first"}, {ID: "x", Label: "last"}}
	if err := q.InsertOrIgnore(ctx, rows); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := q.InsertOrIgnore(ctx, rows); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err := q.UpsertMany(ctx, rows, "id", "label"); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	var inserts, updates int
	if err := pool.QueryRow("SELECT @inserted,@updated").Scan(&inserts, &updates); err != nil || inserts != 1 || updates != 2 {
		t.Fatal(inserts, updates, err)
	}
}

// membershipFixture shares InnoDB tables across connections so concurrent editors see committed links.
func membershipFixture(t *testing.T, hooks orm.Hooks) (*sql.DB, orm.DB, string) {
	t.Helper()
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable MySQL or MariaDB")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	prefix := "snapshot_" + strings.ToLower(rand.Text()) + "_"
	for name, columns := range map[string]string{
		"accounts":    "id BIGINT PRIMARY KEY, tenant_id BIGINT, name VARCHAR(40), version BIGINT, deleted_at TIMESTAMP NULL",
		"tags":        "id VARCHAR(40) PRIMARY KEY, tenant_id BIGINT, label VARCHAR(40)",
		"memberships": "account_id BIGINT, tag_id VARCHAR(40), INDEX(account_id,tag_id)",
	} {
		table := prefix + name
		if _, err := pool.ExecContext(ctx, "CREATE TABLE "+table+" ("+columns+") ENGINE=InnoDB"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.MySQL, Hooks: hooks, Table: func(_, name string) (string, error) {
		return prefix + name, nil
	}})
	for _, query := range []string{
		"accounts VALUES(1,1,'one',1,NULL),(2,1,'two',1,NULL)",
		"tags VALUES('a',1,'first'),('b',1,'second')",
	} {
		if _, err := pool.ExecContext(ctx, "INSERT INTO "+prefix+query); err != nil {
			t.Fatal(err)
		}
	}
	return pool, db, prefix + "memberships"
}

// TestMembershipSnapshot requires a borrowed InnoDB transaction to see the latest bridge rows.
// The caller may already have a consistent read view from before another writer committed.
func TestMembershipSnapshot(t *testing.T) {
	pool, db, table := membershipFixture(t, orm.Hooks{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := pool.ExecContext(ctx, "INSERT INTO "+table+" VALUES(2,'a')"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	owner := catalog.Account{ID: 1}
	if err := owner.EditTags(db).Attach(ctx, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := owner.EditTags(db.BindTx(tx)).Replace(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Inspect physical rows so association loading cannot mask duplicate links.
	var actual string
	err = pool.QueryRowContext(ctx, "SELECT GROUP_CONCAT(account_id, ':', tag_id ORDER BY account_id,tag_id) FROM "+table).Scan(&actual)
	if err != nil || actual != "1:a,2:a" {
		t.Fatal(actual, err)
	}
}

// TestMembershipOwners keeps independent writers from locking the same empty InnoDB index gap.
func TestMembershipOwners(t *testing.T) {
	t.Run("default", func(t *testing.T) { checkMembershipOwners(t, false) })
	t.Run("before", func(t *testing.T) { checkMembershipOwners(t, true) })
}

// checkMembershipOwners waits for both reads before letting either writer insert.
func checkMembershipOwners(t *testing.T, before bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	barrier := func(ctx context.Context, _ orm.DB, e orm.Event) error {
		if e.Table != "tags" {
			return nil
		}
		select {
		case ready <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return nil
		}
	}
	// Observing the target read after execution leaves the default isolation level intact.
	hooks := orm.Hooks{After: barrier}
	if before {
		hooks = orm.Hooks{Before: barrier}
	}
	pool, db, table := membershipFixture(t, hooks)
	done := make(chan error, 2)
	for i, tag := range []string{"a", "b"} {
		go func() {
			owner := catalog.Account{ID: int64(i + 1)}
			done <- owner.EditTags(db).Attach(ctx, tag)
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-done:
			t.Fatal("writer did not reach barrier", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	var actual string
	err := pool.QueryRowContext(ctx, "SELECT GROUP_CONCAT(account_id, ':', tag_id ORDER BY account_id,tag_id) FROM "+table).Scan(&actual)
	if err != nil || actual != "1:a,2:b" {
		t.Fatal(actual, err)
	}
}

// TestMembershipBeforeRead exercises a callback that takes a snapshot before the owner lock.
func TestMembershipBeforeRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	owner := catalog.Account{ID: 1}
	var writer orm.DB
	started := false
	pool, db, table := membershipFixture(t, orm.Hooks{Before: func(ctx context.Context, tx orm.DB, e orm.Event) error {
		if e.Table != "accounts" || started {
			return nil
		}
		started = true
		if _, err := (catalog.Tag{}).Query(tx).Count(ctx); err != nil {
			return err
		}
		// A second connection commits after the hook read but before the first owner lock.
		return owner.EditTags(writer).Attach(ctx, "a")
	}})
	writer = db
	if err := owner.EditTags(db).Clear(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil || n != 0 || !started {
		t.Fatal(n, started, err)
	}
}

// writerPool uses a file for SQLite so writers can hold different connections.
func writerPool(t *testing.T, dialect orm.Dialect) *sql.DB {
	t.Helper()
	driver, dsn := sqlite.DriverName, t.TempDir()+"/writers.sqlite?_pragma=busy_timeout(5000)"
	switch dialect {
	case orm.Postgres:
		driver, dsn = "pgx", os.Getenv("ORM_POSTGRES_DSN")
	case orm.MySQL:
		driver, dsn = "mysql", os.Getenv("ORM_MYSQL_DSN")
	}
	if dsn == "" {
		t.Skip("requires disposable server")
	}
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return pool
}
