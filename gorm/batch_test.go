package orm_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestBatchInsert exercises ID correspondence and independent rollback on each configured database.
func TestBatchInsert(t *testing.T) {
	drivers := []gorm.Dialector{sqlite.Open(":memory:")}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		drivers = append(drivers, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		drivers = append(drivers, mysql.Open(dsn))
	}
	for _, d := range drivers {
		t.Run(d.Name(), func(t *testing.T) { checkBatchInsert(t, d) })
	}
}

// checkBatchInsert commits a caller transaction after a failed batch and checks its persisted boundary.
func checkBatchInsert(t *testing.T, d gorm.Dialector) {
	db, err := gorm.Open(d, &gorm.Config{DisableNestedTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	key := "INTEGER PRIMARY KEY"
	switch d.Name() {
	case "postgres":
		key = "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
	case "mysql":
		key = "BIGINT AUTO_INCREMENT PRIMARY KEY"
		if err := db.Exec("SET SESSION auto_increment_increment = 3").Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("CREATE TEMPORARY TABLE checks (id " + key + ", monitor_id BIGINT NOT NULL, status VARCHAR(64) NOT NULL UNIQUE)").Error; err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	q := uptime.Check{}.Query(db)
	if err := q.InsertMany(ctx, nil); err != nil {
		t.Fatal(err)
	}
	rows := make([]uptime.Check, 32)
	for i := range rows {
		rows[i].Status = fmt.Sprint("check-", i)
	}
	writes := 0
	count := func(*gorm.DB) { writes++ }
	if err := db.Callback().Row().After("gorm:row").Register("batch:row", count); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Create().After("gorm:create").Register("batch:create", count); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	want := len(rows)
	if d.Name() == "postgres" {
		want = 1
	}
	if writes != want {
		t.Fatalf("32 inserts used %d data statements, want %d", writes, want)
	}
	for i, row := range rows {
		got, err := q.ByID(ctx, row.ID)
		if err != nil || got.Status != row.Status {
			t.Fatal(i, row, got, err)
		}
		if i > 0 && d.Name() == "mysql" && row.ID-rows[i-1].ID != 3 {
			t.Fatal("unexpected key step", row.ID)
		}
	}
	failed := []uptime.Check{{Status: "must-rollback"}, {Status: rows[0].Status}}
	if err := q.InsertMany(ctx, failed); err == nil || failed[0].ID != 0 || failed[1].ID != 0 {
		t.Fatal("standalone failure", failed, err)
	}
	if d.Name() == "postgres" {
		for _, stmt := range []string{
			"CREATE FUNCTION pg_temp.skip_batch_row() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.status='skipped' THEN RETURN NULL; END IF; RETURN NEW; END $$",
			"CREATE TRIGGER skip_batch BEFORE INSERT ON checks FOR EACH ROW EXECUTE FUNCTION pg_temp.skip_batch_row()",
		} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatal(err)
			}
		}
		if got, err := q.InsertReturning(ctx, uptime.Check{Status: "skipped"}); !errors.Is(err, gorm.ErrRecordNotFound) || got.ID != 0 {
			t.Fatal("trigger suppressed returned row", got, err)
		}
		skipped := []uptime.Check{{Status: "trigger-rollback"}, {Status: "skipped"}}
		if err := q.InsertMany(ctx, skipped); err == nil || skipped[0].ID != 0 || skipped[1].ID != 0 {
			t.Fatal("trigger suppressed a key", skipped, err)
		}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		inTx := uptime.Check{}.Query(tx)
		saved := []uptime.Check{{Status: "keep"}}
		if err := inTx.InsertMany(ctx, saved); err != nil {
			return err
		}
		for _, failAt := range []int{0, 127, 128, 256} {
			bad := make([]uptime.Check, 257)
			for i := range bad {
				bad[i].Status = fmt.Sprintf("discard-%d-%d", failAt, i)
			}
			bad[failAt].Status = "keep"
			if err := inTx.InsertMany(ctx, bad); err == nil {
				t.Fatalf("accepted duplicate at index %d", failAt)
			}
			for _, row := range bad {
				if row.ID != 0 {
					t.Fatalf("failure at %d published an ID: %v", failAt, row)
				}
			}
			if n, err := inTx.Count(ctx); err != nil || n != 33 {
				t.Fatalf("failure at %d left %d rows, want 33: %v", failAt, n, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := q.All(ctx)
	if err != nil || len(all) != 33 || all[32].Status != "keep" {
		t.Fatal(all, err)
	}
	if err := q.InsertMany(ctx, rows); err == nil {
		t.Fatal("accepted assigned IDs")
	}
	checkImport(t, db, key, &writes)
	checkDirectInsert(t, db, key, &writes)
	checkCanceledImport(t, db)
}

// checkImport checks that skipping key retrieval still protects the caller's transaction.
func checkImport(t *testing.T, db *gorm.DB, key string, writes *int) {
	t.Helper()
	ctx := t.Context()
	q := uptime.Check{}.Query(db)
	if err := q.InsertManyWithoutIDs(ctx, nil); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := q.InsertManyWithoutIDs(canceled, []uptime.Check{{}}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled import", err)
	}
	if err := q.Limit(1).InsertManyWithoutIDs(ctx, []uptime.Check{{}}); err == nil {
		t.Fatal("accepted limited import")
	}
	rows := make([]uptime.Check, 130)
	for i := range rows {
		rows[i].Status = fmt.Sprint("import-", i)
	}
	rows[129].ID = 1
	*writes = 0
	if err := q.InsertManyWithoutIDs(ctx, rows); err == nil || *writes != 0 {
		t.Fatal("expected preflight failure", err, *writes)
	}
	rows[129].ID = 0
	if err := q.InsertManyWithoutIDs(ctx, rows[:32]); err != nil || *writes != 1 {
		t.Fatal("expected one statement", err, *writes)
	}
	for i := range rows[:32] {
		if rows[i].ID != 0 || rows[i].Status != fmt.Sprint("import-", i) {
			t.Fatal("mutated input", rows[i])
		}
	}
	if db.Dialector.Name() == "postgres" {
		if err := q.InsertManyWithoutIDs(ctx, []uptime.Check{{Status: "trigger-check"}, {Status: "skipped"}}); err == nil {
			t.Fatal("accepted trigger-suppressed insert")
		}
	}
	rows[0].Status = "keep-import"
	for i := 1; i < 32; i++ {
		rows[i].Status = fmt.Sprint("second-", i)
	}
	rows[129].Status = "keep-import"
	if err := db.Transaction(func(tx *gorm.DB) error {
		inTx := uptime.Check{}.Query(tx)
		if err := inTx.InsertManyWithoutIDs(ctx, rows[:1]); err != nil {
			return err
		}
		*writes = 0
		if err := inTx.InsertManyWithoutIDs(ctx, rows[1:]); err == nil || *writes != 2 {
			t.Fatal("expected second chunk to fail", err, *writes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Count(ctx); err != nil || n != 66 {
		t.Fatal("unexpected import count", n, err)
	}
	if ok, err := q.Where("status = ?", "keep-import").Exists(ctx); err != nil || !ok {
		t.Fatal("lost prior write", err)
	}

	type entry struct{ ID int64 }
	if err := db.Exec("CREATE TEMPORARY TABLE empty_entries (id " + key + ")").Error; err != nil {
		t.Fatal(err)
	}
	entries := orm.Model(db, "empty_entries", "id", func(e *entry) *int64 { return &e.ID })
	if err := entries.InsertManyWithoutIDs(ctx, make([]entry, 3)); err != nil {
		t.Fatal(err)
	}
	if n, err := entries.Count(ctx); err != nil || n != 3 {
		t.Fatal("default-only rows", n, err)
	}
}

// TestAssignedBatchConflict preserves existing InsertMany callers that supply a conflict policy.
func TestAssignedBatchConflict(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE entries (slug TEXT PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	type entry struct{ Slug string }
	ctx := t.Context()
	query := orm.Model(db.Clauses(clause.OnConflict{DoNothing: true}), "entries", "slug", func(e *entry) *string { return &e.Slug })
	if err := query.InsertManyWithoutIDs(ctx, []entry{{"first"}, {"second"}}); err != nil {
		t.Fatal(err)
	}
	if err := query.InsertMany(ctx, []entry{{"first"}, {"third"}}); err != nil {
		t.Fatal(err)
	}
	if err := query.InsertManyWithoutIDs(ctx, []entry{{"first"}, {"fourth"}}); err == nil {
		t.Fatal("accepted a partial import")
	}
	var count int64
	if err := db.Table("entries").Count(&count).Error; err != nil || count != 3 {
		t.Fatal("failed import did not roll back", count, err)
	}
}

// TestMySQLBatchPreparation counts server commands independently of elapsed network time.
func TestMySQLBatchPreparation(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires MySQL")
	}
	db, err := gorm.Open(mysql.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Exec("CREATE TEMPORARY TABLE checks (id BIGINT AUTO_INCREMENT PRIMARY KEY, monitor_id BIGINT NOT NULL, status VARCHAR(64) NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := db.Callback().Create().Before("gorm:create").Register("batch:pool", func(current *gorm.DB) {
		calls++
		if got, err := current.DB(); err != nil || got != pool {
			t.Fatalf("callback lost pool: %v", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	q := uptime.Check{}.Query(tx)
	rows := make([]uptime.Check, 32)
	prepared := mysqlCommands(t, tx, "Com_stmt_prepare")
	executed := mysqlCommands(t, tx, "Com_stmt_execute")
	closed := mysqlCommands(t, tx, "Com_stmt_close")
	if err := q.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	prepared = mysqlCommands(t, tx, "Com_stmt_prepare") - prepared
	executed = mysqlCommands(t, tx, "Com_stmt_execute") - executed
	closed = mysqlCommands(t, tx, "Com_stmt_close") - closed
	t.Logf("prepared=%d executed=%d closed=%d", prepared, executed, closed)
	if prepared != 1 || executed != len(rows) || closed != 1 || calls != len(rows) {
		t.Fatalf("expected one reusable insert with a callback per row, got %d callbacks", calls)
	}
}

// TestWidePostgresBatch crosses the extended protocol parameter limit by one value.
func TestWidePostgresBatch(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	type wide struct {
		ID     int64
		Values [512]int32
	}
	table := orm.Model(tx, "wide_entries", "id", func(row *wide) *int64 { return &row.ID })
	ddl := "CREATE TEMPORARY TABLE wide_entries (id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
	for i := range 512 {
		name := fmt.Sprintf("v%d", i)
		ddl += ", " + name + " INT NOT NULL"
		orm.Field(table, name, func(row *wide) *int32 { return &row.Values[i] })
	}
	if err := tx.Exec(ddl + ")").Error; err != nil {
		t.Fatal(err)
	}
	rows := make([]wide, 128)
	for i := range rows {
		rows[i].Values[511] = int32(i + 1)
	}
	if err := table.InsertDirect(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	var sum int64
	if err := tx.Raw("SELECT SUM(v511) FROM wide_entries").Row().Scan(&sum); err != nil || sum != 128*129/2 {
		t.Fatal(sum, err)
	}
	var widths []int
	if err := db.Callback().Row().Before("gorm:row").Register("batch:width", func(current *gorm.DB) {
		widths = append(widths, len(current.Statement.Vars))
	}); err != nil {
		t.Fatal(err)
	}
	if err := table.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if len(widths) != 2 || widths[0] != 127*512 || widths[1] != 512 {
		t.Fatalf("unexpected chunk widths: %v", widths)
	}
	ids := make([]int64, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	stored, err := table.ByIDs(t.Context(), ids)
	if err != nil || len(stored) != len(rows) {
		t.Fatal(len(stored), err)
	}
	for i, row := range rows {
		if got := stored[row.ID]; got == nil || *got != row {
			t.Fatalf("lost input %d", i)
		}
	}
}

// checkCanceledImport commits the caller's work after cancellation between chunks or after the final statement.
func checkCanceledImport(t *testing.T, db *gorm.DB) {
	t.Helper()
	var cancel context.CancelFunc
	var remaining int
	if err := db.Callback().Create().After("gorm:create").Register("batch:cancel", func(tx *gorm.DB) {
		if remaining > 0 && tx.RowsAffected > 0 {
			remaining--
			if remaining == 0 {
				cancel()
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("cancel_after_%d", at), func(t *testing.T) {
			prefix := fmt.Sprintf("canceled-%d-", at)
			rows := make([]uptime.Check, 257)
			for i := range rows {
				rows[i].Status = fmt.Sprintf("%s%d", prefix, i)
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			cancel = stop
			keep := fmt.Sprintf("prior-%d", at)
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("INSERT INTO checks (monitor_id,status) VALUES (?,?)", 1, keep).Error; err != nil {
					return err
				}
				remaining = at
				err := uptime.Check{}.Query(tx).InsertManyWithoutIDs(ctx, rows)
				if remaining != 0 || !errors.Is(err, context.Canceled) {
					t.Errorf("expected cancellation after chunk %d, got %v with %d chunks left", at, err, remaining)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			q := uptime.Check{}.Query(db)
			if ok, err := q.Where("status = ?", keep).Exists(t.Context()); err != nil || !ok {
				t.Fatal("lost earlier write", err)
			}
			if n, err := q.Where("status LIKE ?", prefix+"%").Count(t.Context()); err != nil || n != 0 {
				t.Fatalf("committed %d canceled rows, err %v", n, err)
			}
		})
	}
}

// mysqlCommands observes only statements on this transaction's connection.
func mysqlCommands(t *testing.T, tx *gorm.DB, name string) int {
	t.Helper()
	var label string
	var n int
	if err := tx.Raw("SHOW SESSION STATUS LIKE '"+name+"'").Row().Scan(&label, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMySQLImportPreparation checks the preparation budget and pool visibility inside a caller transaction.
func TestMySQLImportPreparation(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires MySQL")
	}
	db, name := openImportTable(t, mysql.Open(dsn))
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	q := items(tx, name)
	rows := make([]item, 32)
	for i := range rows {
		n := fmt.Sprint(i)
		rows[i] = item{Source: "src", Name: n, Label: n}
	}
	if err := q.InsertDirect(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].Revision = 1
	}
	updates := 0
	if err := db.Callback().Update().Before("gorm:update").Register("import:pool", func(current *gorm.DB) {
		updates++
		if got, err := current.DB(); err != nil || got != pool {
			t.Fatal("lost active pool", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	prepared, closed := mysqlCommands(t, tx, "Com_stmt_prepare"), mysqlCommands(t, tx, "Com_stmt_close")
	conflict := orm.Conflict{Columns: []string{"source", "name"}, Update: []string{"revision"}}
	if err := q.UpsertMany(t.Context(), rows, conflict); err != nil {
		t.Fatal(err)
	}
	prepared = mysqlCommands(t, tx, "Com_stmt_prepare") - prepared
	closed = mysqlCommands(t, tx, "Com_stmt_close") - closed
	// Index discovery can add a third prepare depending on the driver's interpolation setting.
	if prepared < 2 || prepared > 3 || closed != prepared || updates != len(rows) {
		t.Fatalf("prepared=%d closed=%d callbacks=%d", prepared, closed, updates)
	}
	// Ignored duplicates always need a locking lookup, even with clientFoundRows enabled.
	prepared, closed = mysqlCommands(t, tx, "Com_stmt_prepare"), mysqlCommands(t, tx, "Com_stmt_close")
	if err := q.UpsertMany(t.Context(), rows, orm.Conflict{Columns: conflict.Columns}); err != nil {
		t.Fatal(err)
	}
	prepared = mysqlCommands(t, tx, "Com_stmt_prepare") - prepared
	closed = mysqlCommands(t, tx, "Com_stmt_close") - closed
	if prepared < 2 || prepared > 3 || closed != prepared || updates != len(rows) {
		t.Fatalf("ignored duplicates prepared=%d closed=%d callbacks=%d", prepared, closed, updates)
	}
	// A different unique index rejects the second input after the first update succeeded.
	rows[0].Revision = 2
	rows[1].Name = "unrelated"
	prepared, closed = mysqlCommands(t, tx, "Com_stmt_prepare"), mysqlCommands(t, tx, "Com_stmt_close")
	if err := q.UpsertMany(t.Context(), rows[:2], conflict); err == nil {
		t.Fatal("accepted unrelated duplicate")
	}
	prepared = mysqlCommands(t, tx, "Com_stmt_prepare") - prepared
	closed = mysqlCommands(t, tx, "Com_stmt_close") - closed
	if prepared < 2 || closed != prepared {
		t.Fatal("leaked statement after rollback", prepared, closed)
	}
	if _, ok := tx.Statement.ConnPool.(*sql.Tx); !ok {
		t.Fatal("changed caller's connection")
	}
	if n, err := q.Where("revision = ?", 1).Count(t.Context()); err != nil || n != int64(len(rows)) {
		t.Fatal(n, err)
	}
}

// TestSQLiteIdentity separates a mapped key from the implicit rowid and checks trigger gaps and suppressed rows.
func TestSQLiteIdentity(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	q := uptime.Check{}.Query(db)

	exec("CREATE TABLE checks (id BIGINT PRIMARY KEY DEFAULT 700,monitor_id INTEGER,status TEXT)")
	rows := []uptime.Check{{MonitorID: 1, Status: "visible"}}
	if err := q.InsertMany(ctx, rows); err != nil || rows[0].ID != 700 {
		t.Fatal(rows, err)
	}
	exec("DROP TABLE checks")
	exec("CREATE TABLE checks (id INTEGER PRIMARY KEY,monitor_id INTEGER,status TEXT)")
	exec("CREATE TRIGGER gaps AFTER INSERT ON checks WHEN NEW.monitor_id>0 BEGIN INSERT INTO checks (monitor_id,status) VALUES (0,'audit'); END")
	exec("CREATE TRIGGER skip BEFORE INSERT ON checks WHEN NEW.status='skip' BEGIN SELECT RAISE(IGNORE); END")
	rows = []uptime.Check{{MonitorID: 1}, {MonitorID: 2}, {MonitorID: 3}}
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if r.ID != int64(2*i+1) {
			t.Fatal(rows)
		}
	}
	rejected := []uptime.Check{{MonitorID: 4}, {Status: "skip"}}
	if err := q.InsertMany(ctx, rejected); err == nil || rejected[0].ID != 0 || rejected[1].ID != 0 {
		t.Fatal(rejected, err)
	}
	if count, err := q.Count(ctx); err != nil || count != 6 {
		t.Fatal(count, err)
	}
}

// TestIgnoredMySQLIdentity requires a stored row for every generated key, even with INSERT IGNORE.
func TestIgnoredMySQLIdentity(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires MySQL")
	}
	db, table := openImportTable(t, mysql.Open(dsn))
	ctx := t.Context()
	q := items(db, table)
	first := item{Name: "a", Source: "feed", Label: "a"}
	if err := q.Insert(ctx, &first); err != nil {
		t.Fatal(err)
	}
	ignored := items(db.Clauses(clause.Insert{Modifier: "IGNORE"}), table)
	duplicate := item{Name: "a", Source: "feed", Label: "a"}
	if err := ignored.Insert(ctx, &duplicate); err == nil || duplicate.ID != 0 {
		t.Fatal(duplicate, err)
	}
	rows := []item{{Name: "b", Source: "feed", Label: "b"}, duplicate}
	if err := ignored.InsertMany(ctx, rows); err == nil || rows[0].ID != 0 || rows[1].ID != 0 {
		t.Fatal(rows, err)
	}
	if n, err := q.Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
