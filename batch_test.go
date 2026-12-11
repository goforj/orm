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
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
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
	err = db.Transaction(func(tx *gorm.DB) error {
		inTx := uptime.Check{}.Query(tx)
		saved := []uptime.Check{{Status: "keep"}}
		if err := inTx.InsertMany(ctx, saved); err != nil {
			return err
		}
		bad := []uptime.Check{{Status: "discard"}, {Status: "keep"}}
		if err := inTx.InsertMany(ctx, bad); err == nil || bad[0].ID != 0 || bad[1].ID != 0 {
			t.Fatal("failed batch published IDs", bad, err)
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
