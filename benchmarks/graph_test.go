package benchmarks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// note keeps the same navigation space as uptime.Note without asking GORM to infer inverse mappings.
type note struct {
	ID        int64
	OwnerID   int64
	OwnerKind string
	Body      string
	Check     *check   `gorm:"-"`
	Monitor   *monitor `gorm:"-"`
}

// graphFixture gives every check two notes and a distractor with a matching ID but different owner kind.
func graphFixture(t testing.TB, db *gorm.DB) *gorm.DB {
	t.Helper()
	tx := fixture(t, db)
	if db.Name() == "mysql" {
		t.Cleanup(func() {
			if err := tx.Exec("DROP TEMPORARY TABLE IF EXISTS notes").Error; err != nil {
				t.Error(err)
			}
		})
	}
	for _, q := range []string{
		"UPDATE monitors SET enabled = false WHERE id % 2 = 0",
		"CREATE TEMPORARY TABLE notes (id BIGINT PRIMARY KEY,owner_id BIGINT NOT NULL,owner_kind VARCHAR(16) NOT NULL,body TEXT NOT NULL)",
		"INSERT INTO notes SELECT id*3, id, 'monitor', 'skip' FROM checks",
		"INSERT INTO notes SELECT id*3+1, id, 'check', 'first' FROM checks",
		"INSERT INTO notes SELECT id*3+2, id, 'check', 'second' FROM checks",
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

// measurePage times only the fetch and assembly after warming the schema and checking the result.
func measurePage[M any](b *testing.B, fetch func() ([]M, error)) {
	b.Helper()
	if rows, err := fetch(); err != nil || len(rows) != batchSize {
		b.Fatal(len(rows), err)
	}
	b.ReportAllocs()
	for b.Loop() {
		rows, err := fetch()
		if err != nil || len(rows) != batchSize {
			b.Fatal(len(rows), err)
		}
	}
	b.ReportMetric(batchSize, "parents/op")
}

// forjPage starts each request with a fresh model query.
func forjPage(ctx context.Context, tx *gorm.DB, nested bool) func() ([]uptime.Monitor, error) {
	return func() ([]uptime.Monitor, error) {
		q := uptime.Monitor{}.Query(tx).Where("enabled = ?", true).OrderByDesc("id").Limit(batchSize)
		if nested {
			q = q.WithChecks(uptime.Check{}.WithNotes())
		}
		return q.All(ctx)
	}
}

// gormPage applies the same order at each level and restricts the polymorphic edge.
func gormPage(ctx context.Context, tx *gorm.DB, nested bool) func() ([]monitor, error) {
	return func() ([]monitor, error) {
		var rows []monitor
		q := tx.WithContext(ctx).Where("enabled = ?", true).Order("id DESC").Limit(batchSize)
		if nested {
			q = q.Preload("Checks", func(d *gorm.DB) *gorm.DB { return d.Order("id") }).
				Preload("Checks.Notes", func(d *gorm.DB) *gorm.DB { return d.Where("owner_kind = ?", "check").Order("id") })
		}
		err := q.Find(&rows).Error
		return rows, err
	}
}

// sqlPage reuses statement text for the fixture's known parent and child counts.
func sqlPage(ctx context.Context, db *gorm.DB, nested bool) func() ([]monitor, error) {
	tx := db.Statement.ConnPool.(*sql.Tx)
	bind := func(q string) string { return bindSQL(q, db.Name() == "postgres") }
	keys := func(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
	page := bind("SELECT id,name,enabled,last_status,owner_id FROM monitors WHERE enabled = ? ORDER BY id DESC LIMIT ?")
	children := bind("SELECT id,monitor_id,status FROM checks WHERE monitor_id IN (" + keys(batchSize) + ") ORDER BY id")
	notes := bind("SELECT id,owner_id,owner_kind,body FROM notes WHERE owner_kind = ? AND owner_id IN (" + keys(batchSize*checksPerMonitor) + ") ORDER BY id")
	return func() ([]monitor, error) {
		rows, err := readMonitors(ctx, tx, page, true, batchSize)
		if err != nil || !nested {
			return rows, err
		}
		if err := loadChecks(ctx, tx, children, rows); err != nil {
			return nil, err
		}
		err = loadNotes(ctx, tx, notes, rows)
		return rows, err
	}
}

// loadNotes indexes checks after their slices have finished growing so all pointers stay valid.
func loadNotes(ctx context.Context, tx *sql.Tx, query string, parents []monitor) error {
	args := make([]any, 1, 1+len(parents)*checksPerMonitor)
	args[0] = "check"
	byID := make(map[int64]*check, len(parents)*checksPerMonitor)
	for _, parent := range parents {
		for i := range parent.Checks {
			c := &parent.Checks[i]
			args = append(args, c.ID)
			byID[c.ID] = c
		}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n note
		if err := rows.Scan(&n.ID, &n.OwnerID, &n.OwnerKind, &n.Body); err != nil {
			return err
		}
		c := byID[n.OwnerID]
		if c == nil {
			return fmt.Errorf("unexpected check %d", n.OwnerID)
		}
		c.Notes = append(c.Notes, n)
	}
	return rows.Err()
}

// TestGraphPages compares every field and the order of all three levels outside the benchmark.
func TestGraphPages(t *testing.T) {
	for _, dialect := range databaseDialects() {
		t.Run(dialect.Name(), func(t *testing.T) {
			db, err := gorm.Open(dialect)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.Close() })
			tx := graphFixture(t, db)
			for _, nested := range []bool{false, true} {
				rows, err := sqlPage(t.Context(), tx, nested)()
				if err != nil || len(rows) != batchSize {
					t.Fatal(len(rows), err)
				}
				checkGraph(t, rows, nested)
				want := pageJSON(t, rows)
				gormRows, err := gormPage(t.Context(), tx, nested)()
				if err != nil {
					t.Fatal(err)
				}
				if pageJSON(t, gormRows) != want {
					t.Fatalf("GORM page differs, nested=%v", nested)
				}
				forjRows, err := forjPage(t.Context(), tx, nested)()
				if err != nil {
					t.Fatal(err)
				}
				if pageJSON(t, forjRows) != want {
					t.Fatalf("GoForj page differs, nested=%v", nested)
				}
			}
		})
	}
}

// pageJSON compares model types with matching field names without changing the measured code.
func pageJSON[M any](t *testing.T, rows []M) string {
	t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// checkGraph validates the SQL reference independently so a shared omission cannot pass the comparison.
func checkGraph(t *testing.T, rows []monitor, nested bool) {
	t.Helper()
	expectedChecks := 0
	if nested {
		expectedChecks = checksPerMonitor
	}
	for i, m := range rows {
		if m.ID != int64(seedRows-1-2*i) || !m.Enabled || len(m.Checks) != expectedChecks {
			t.Fatalf("monitor at %d: id=%d enabled=%t checks=%d", i, m.ID, m.Enabled, len(m.Checks))
		}
		for j, c := range m.Checks {
			if c.MonitorID != m.ID || (j > 0 && c.ID <= m.Checks[j-1].ID) {
				t.Fatalf("misplaced check %d at monitor %d position %d", c.ID, m.ID, j)
			}
			if len(c.Notes) != 2 || c.Notes[0].Body != "first" || c.Notes[1].Body != "second" {
				t.Fatalf("unexpected notes for check %d: %+v", c.ID, c.Notes)
			}
			for _, n := range c.Notes {
				if n.OwnerKind != "check" || n.OwnerID != c.ID {
					t.Fatalf("unexpected note for check %d: %+v", c.ID, n)
				}
			}
		}
	}
}
