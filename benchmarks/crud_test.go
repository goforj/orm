// Package benchmarks compares application-level database operations on the same connection and schema.
package benchmarks

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"goforj.dev/orm/gorm/examples/dashboard/uptime"
	"goforj.dev/sqlite/gorm"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const batchSize = 32
const seedRows = 128
const checksPerMonitor = 3

// monitor maps the same five scalar columns and related records for native GORM and database/sql.
type monitor struct {
	ID         int64
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
	Checks     []check
	Notes      []uptime.Note `gorm:"-"`
}

// TableName selects the same table used by the generated model.
func (monitor) TableName() string { return "monitors" }

// check mirrors the GoForj check projection and the size of its navigation fields.
type check struct {
	ID        int64
	MonitorID int64
	Status    string
	Monitor   *monitor `gorm:"-"`
	Notes     []note   `gorm:"foreignKey:OwnerID"`
}

// TableName selects the same child table used by the GoForj relationship.
func (check) TableName() string { return "checks" }

// client keeps the benchmark loop and result checks identical for all implementations.
type client struct {
	insert     func() (int64, error)
	bulkInsert func() (int64, error)
	withoutIDs func() error
	update     func(size int, status string) (int64, error)
	byID       func() (int64, error)
	page       func(children bool) (int64, error)
}

// BenchmarkDatabase measures SQL execution separately from opening a connection or committing the transaction.
func BenchmarkDatabase(b *testing.B) {
	run := func(b *testing.B, dialect gorm.Dialector) {
		db, err := gorm.Open(dialect, &gorm.Config{SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			b.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			b.Fatal(err)
		}
		pool.SetMaxOpenConns(1)
		// Application models are normally cached after the first native GORM query.
		if err := (&gorm.Statement{DB: db}).Parse(&monitor{}); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { pool.Close() })
		for _, op := range []string{"filtered32", "nested32"} {
			for _, api := range []string{"sql", "gorm", "goforj", "native"} {
				b.Run("op="+op+"/api="+api, func(b *testing.B) {
					tx := graphFixture(b, db)
					nested := op == "nested32"
					switch api {
					case "sql":
						measurePage(b, sqlPage(b.Context(), tx, nested))
					case "gorm":
						measurePage(b, gormPage(b.Context(), tx, nested))
					case "native":
						measurePage(b, nativePage(b.Context(), tx, nested))
					case "goforj":
						measurePage(b, forjPage(b.Context(), tx, nested))
					}
				})
			}
		}
		for _, op := range []string{"insert1", "update1", "select1", "select32", "update32", "insert32_loop", "insert32_bulk", "insert32_without_ids", "preload32"} {
			for _, api := range []string{"sql", "gorm", "goforj", "native"} {
				b.Run("op="+op+"/api="+api, func(b *testing.B) {
					tx := fixture(b, db)
					var c client
					switch api {
					case "sql":
						c = sqlClient(b.Context(), tx)
					case "gorm":
						c = gormClient(b.Context(), tx)
					case "goforj":
						c = forjClient(b.Context(), tx)
					case "native":
						c = nativeClient(b.Context(), tx)
					}
					measure(b, tx, c, op)
				})
			}
		}
	}
	for _, d := range databaseDialects() {
		b.Run("db="+d.Name(), func(b *testing.B) { run(b, d) })
	}
}

// TestInsertWithoutIDs checks the stored values even when the timed benchmarks are skipped.
func TestInsertWithoutIDs(t *testing.T) {
	for _, dialect := range databaseDialects() {
		t.Run(dialect.Name(), func(t *testing.T) {
			tx := writeFixture(t, dialect)
			ctx := t.Context()
			for i, c := range []client{sqlClient(ctx, tx), gormClient(ctx, tx), forjClient(ctx, tx), nativeClient(ctx, tx)} {
				if err := c.withoutIDs(); err != nil {
					t.Fatal(err)
				}
				checkInserted(t, tx, int64(i+1)*batchSize)
			}
		})
	}
}

// databaseDialects runs the same correctness checks and measurements on every configured engine.
func databaseDialects() []gorm.Dialector {
	dialects := []gorm.Dialector{sqlite.Open(":memory:")}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		dialects = append(dialects, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		dialects = append(dialects, mysql.Open(dsn))
	}
	return dialects
}

// fixture uses transaction-local temporary tables so every sample starts with the same indexed data.
func fixture(b testing.TB, db *gorm.DB) *gorm.DB {
	b.Helper()
	tx := db.Begin()
	if tx.Error != nil {
		b.Fatal(tx.Error)
	}
	b.Cleanup(func() {
		if err := tx.Rollback().Error; err != nil {
			b.Error(err)
		}
	})
	if db.Dialector.Name() == "mysql" {
		seedMySQL(b, tx)
		return tx
	}
	key := "INTEGER PRIMARY KEY"
	if tx.Dialector.Name() == "postgres" {
		key = "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
	}
	queries := []string{
		"CREATE TEMP TABLE monitors (id " + key + ",name TEXT NOT NULL,enabled BOOLEAN NOT NULL,last_status TEXT NOT NULL,owner_id BIGINT)",
		"CREATE TEMP TABLE checks (id " + key + ",monitor_id BIGINT NOT NULL,status TEXT NOT NULL)",
		"CREATE INDEX checks_by_monitor ON checks(monitor_id)",
		fmt.Sprintf("WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < %d) INSERT INTO monitors(name,enabled,last_status,owner_id) SELECT 'seed',true,'ready',n FROM seq ORDER BY n", seedRows),
	}
	for range checksPerMonitor {
		queries = append(queries, "INSERT INTO checks(monitor_id,status) SELECT id,'ok' FROM monitors ORDER BY id")
	}
	for _, q := range queries {
		if err := tx.Exec(q).Error; err != nil {
			b.Fatal(err)
		}
	}
	return tx
}

// seedMySQL uses connection-local tables and explicit seed IDs to avoid INSERT SELECT reserving extra auto-increment values.
func seedMySQL(b testing.TB, tx *gorm.DB) {
	b.Helper()
	// MySQL preserves temporary table definitions across rollback on the reused connection.
	b.Cleanup(func() {
		if err := tx.Exec("DROP TEMPORARY TABLE IF EXISTS checks, monitors").Error; err != nil {
			b.Error(err)
		}
	})
	for _, ddl := range []string{
		"CREATE TEMPORARY TABLE monitors (id BIGINT AUTO_INCREMENT PRIMARY KEY,name TEXT NOT NULL,enabled BOOLEAN NOT NULL,last_status TEXT NOT NULL,owner_id BIGINT)",
		"CREATE TEMPORARY TABLE checks (id BIGINT AUTO_INCREMENT PRIMARY KEY,monitor_id BIGINT NOT NULL,status TEXT NOT NULL,INDEX checks_by_monitor(monitor_id))",
	} {
		if err := tx.Exec(ddl).Error; err != nil {
			b.Fatal(err)
		}
	}
	args := make([]any, 0, seedRows*2)
	for id := 1; id <= seedRows; id++ {
		args = append(args, id, id)
	}
	values := strings.TrimSuffix(strings.Repeat("(?, 'seed', TRUE, 'ready', ?),", seedRows), ",")
	if err := tx.Exec("INSERT INTO monitors(id,name,enabled,last_status,owner_id) VALUES "+values, args...).Error; err != nil {
		b.Fatal(err)
	}
	for i := range checksPerMonitor {
		if err := tx.Exec("INSERT INTO checks(id,monitor_id,status) SELECT id+?,id,'ok' FROM monitors ORDER BY id", i*seedRows).Error; err != nil {
			b.Fatal(err)
		}
	}
}

// measure checks identities, affected rows and materialized results for every measured operation.
func measure(b *testing.B, tx *gorm.DB, c client, op string) {
	b.Helper()
	statuses := [2]string{"down", "up"}
	var iterations int64
	size := 1
	switch op {
	case "insert32_loop", "insert32_bulk", "insert32_without_ids", "update32", "select32", "preload32":
		size = batchSize
	}
	b.ReportAllocs()
	for b.Loop() {
		var got, want int64
		var err error
		switch op {
		case "insert1", "insert32_loop", "insert32_bulk":
			if op == "insert32_bulk" {
				got, err = c.bulkInsert()
			} else {
				for range size {
					got, err = c.insert()
					if err != nil {
						break
					}
				}
			}
			want = seedRows + (iterations+1)*int64(size)
		case "insert32_without_ids":
			err = c.withoutIDs()
		case "update1", "update32":
			got, err = c.update(size, statuses[iterations%2])
			want = int64(size)
		case "select1":
			got, err = c.byID()
			want = 1
		case "select32", "preload32":
			children := op == "preload32"
			got, err = c.page(children)
			want = batchSize
			if children {
				want += batchSize * checksPerMonitor
			}
		}
		if err != nil || got != want {
			b.Fatalf("%s: got %d, want %d, err %v", op, got, want, err)
		}
		iterations++
	}
	b.ReportMetric(float64(size), "parents/op")
	var count int64
	switch op {
	case "insert1", "insert32_loop", "insert32_bulk", "insert32_without_ids":
		checkInserted(b, tx, int64(size)*iterations)
	case "update1", "update32":
		if err := tx.Table("monitors").Where("last_status = ?", statuses[(iterations-1)%2]).Count(&count).Error; err != nil || count != int64(size) {
			b.Fatal("updated records", count, err)
		}
	}
}

// newMonitors gives both GoForj batch operations the same inputs.
func newMonitors() []uptime.Monitor {
	rows := make([]uptime.Monitor, batchSize)
	for i := range rows {
		rows[i] = uptime.Monitor{Name: "new", Enabled: true, LastStatus: "ready"}
	}
	return rows
}

// checkInserted verifies persisted values outside the timed loop.
func checkInserted(b testing.TB, tx *gorm.DB, want int64) {
	b.Helper()
	var count int64
	if err := tx.Table("monitors").Where("name = ? AND enabled = ? AND last_status = ? AND owner_id IS NULL", "new", true, "ready").Count(&count).Error; err != nil || count != want {
		b.Fatal("inserted records", count, err)
	}
}

// forjClient exercises public model entry points, including construction of each operation's query.
func forjClient(ctx context.Context, tx *gorm.DB) client {
	return client{
		insert: func() (int64, error) {
			m := uptime.Monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			err := m.Query(tx).Insert(ctx, &m)
			return m.ID, err
		},
		bulkInsert: func() (int64, error) {
			rows := newMonitors()
			err := rows[0].Query(tx).InsertMany(ctx, rows)
			return rows[len(rows)-1].ID, err
		},
		withoutIDs: func() error {
			rows := newMonitors()
			return rows[0].Query(tx).InsertManyWithoutIDs(ctx, rows)
		},
		update: func(size int, status string) (int64, error) {
			return uptime.Monitor{}.Query(tx).Where("id BETWEEN ? AND ?", 1, size).Update(ctx, uptime.MonitorStatusUpdate{LastStatus: status})
		},
		byID: func() (int64, error) {
			m, err := (uptime.Monitor{}).Query(tx).ByID(ctx, 1)
			return m.ID, err
		},
		page: func(children bool) (int64, error) {
			q := uptime.Monitor{}.Query(tx).Limit(batchSize)
			if children {
				q = q.WithChecks()
			}
			rows, err := q.All(ctx)
			n := len(rows)
			for _, m := range rows {
				n += len(m.Checks)
			}
			return int64(n), err
		},
	}
}

// monitorInput leaves the generated key out of GORM's schema so Create skips ID readback.
type monitorInput struct {
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
}

// monitorInputs supplies the same four values to the SQL and GORM inserts.
func monitorInputs() []monitorInput {
	rows := make([]monitorInput, batchSize)
	for i := range rows {
		rows[i] = monitorInput{Name: "new", Enabled: true, LastStatus: "ready"}
	}
	return rows
}

// gormClient uses the corresponding native, model-backed GORM operations on the same transaction.
func gormClient(ctx context.Context, tx *gorm.DB) client {
	returning := clause.Returning{Columns: []clause.Column{{Name: "id"}}}
	return client{
		insert: func() (int64, error) {
			m := monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			err := tx.WithContext(ctx).Clauses(returning).Create(&m).Error
			return m.ID, err
		},
		bulkInsert: func() (int64, error) {
			rows := make([]monitor, batchSize)
			for i := range rows {
				rows[i] = monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			}
			err := tx.WithContext(ctx).Clauses(returning).Create(&rows).Error
			return rows[len(rows)-1].ID, err
		},
		withoutIDs: func() error {
			rows := monitorInputs()
			return tx.WithContext(ctx).Table("monitors").Create(&rows).Error
		},
		update: func(size int, status string) (int64, error) {
			r := tx.WithContext(ctx).Model(&monitor{}).Where("id BETWEEN ? AND ?", 1, size).Update("last_status", status)
			return r.RowsAffected, r.Error
		},
		byID: func() (int64, error) {
			var m monitor
			err := tx.WithContext(ctx).First(&m, 1).Error
			return m.ID, err
		},
		page: func(children bool) (int64, error) {
			var rows []monitor
			q := tx.WithContext(ctx).Order("id").Limit(batchSize)
			if children {
				q = q.Preload("Checks", func(d *gorm.DB) *gorm.DB { return d.Order("id") })
			}
			err := q.Find(&rows).Error
			n := len(rows)
			for _, m := range rows {
				n += len(m.Checks)
			}
			return int64(n), err
		},
	}
}
