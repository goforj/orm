package orm_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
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
		bad := make([]uptime.Check, 130)
		for i := range bad {
			bad[i].Status = fmt.Sprint("discard-", i)
		}
		bad[len(bad)-1].Status = "keep"
		if err := inTx.InsertMany(ctx, bad); err == nil {
			t.Fatal("accepted duplicate in the second chunk")
		}
		for _, row := range bad {
			if row.ID != 0 {
				t.Fatal("failed batch published an ID", row)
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
}
