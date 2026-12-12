package benchmarks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"github.com/goforj/orm/native/dashboard"
	"gorm.io/gorm"
)

// writeFixture keeps all clients on the temporary schema in the caller's transaction.
func writeFixture(t testing.TB, d gorm.Dialector) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(d, &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return fixture(t, db)
}

// ingestion keeps input construction and ID resets outside the timed operation.
type ingestion struct {
	rows      []uptime.Check
	native    []check
	generated []dashboard.Check
	ids       []int64
}

// newIngestion gives every monitor the same number of new observations.
func newIngestion() ingestion {
	in := ingestion{generated: make([]dashboard.Check, 2048), rows: make([]uptime.Check, 2048), native: make([]check, 2048), ids: make([]int64, seedRows)}
	for i := range in.ids {
		in.ids[i] = int64(i + 1)
	}
	for i := range in.rows {
		id := in.ids[i%seedRows]
		in.rows[i] = uptime.Check{MonitorID: id, Status: "up"}
		in.generated[i] = dashboard.Check{MonitorID: id, Status: "up"}
		in.native[i] = check{MonitorID: id, Status: "up"}
	}
	return in
}

// record includes SQL construction and both writes within the same caller savepoint.
func (in ingestion) record(db *gorm.DB, api string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		ctx := tx.Statement.Context
		switch api {
		case "native", "native_exact":
			db := nativeSession(tx)
			q := dashboard.Check{}.Query(db)
			insert := q.InsertManyWithoutIDs
			if api == "native_exact" {
				insert = q.InsertMany
			}
			if err := insert(ctx, in.generated); err != nil {
				return err
			}
			_, err := dashboard.Monitor{}.Query(db).WhereIDs(in.ids).Update(ctx, dashboard.Status{LastStatus: "up"})
			return err
		case "sql":
			return in.recordSQL(tx)
		case "gorm_maps", "gorm":
			var err error
			if api == "gorm_maps" {
				err = tx.Transaction(in.insertMaps)
			} else {
				err = tx.Omit("Notes").CreateInBatches(&in.native, 128).Error
			}
			if err != nil {
				return err
			}
			return tx.Model(&monitor{}).Where("id IN ?", in.ids).Update("last_status", "up").Error
		}
		q := uptime.Check{}.Query(tx)
		insert := q.InsertManyWithoutIDs
		switch api {
		case "direct":
			insert = q.InsertDirect
		case "exact":
			insert = q.InsertMany
		case "callbacks":
		default:
			return errors.New("unknown ingestion client")
		}
		if err := insert(ctx, in.rows); err != nil {
			return err
		}
		_, err := uptime.Monitor{}.Query(tx).WhereIDs(in.ids).Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "up"})
		return err
	})
}

// insertMaps matches the callback destination and chunk size without requesting generated IDs.
func (in ingestion) insertMaps(write *gorm.DB) error {
	for batch := range slices.Chunk(in.rows, 128) {
		values := make([]map[string]any, len(batch))
		for i, row := range batch {
			values[i] = map[string]any{"monitor_id": row.MonitorID, "status": row.Status}
		}
		result := write.Table("checks").Create(&values)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(batch)) {
			return errors.New("incomplete map insert")
		}
	}
	return nil
}

// recordSQL matches the callback and native GORM insert width without requesting generated IDs.
func (in ingestion) recordSQL(tx *gorm.DB) error {
	ctx := tx.Statement.Context
	pool := tx.Statement.ConnPool
	pg := tx.Name() == "postgres"
	const width = 128
	query := bindSQL("INSERT INTO checks (monitor_id,status) VALUES "+strings.TrimSuffix(strings.Repeat("(?,?),", width), ","), pg)
	args := make([]any, 0, width*2)
	for batch := range slices.Chunk(in.rows, width) {
		args = args[:0]
		for _, r := range batch {
			args = append(args, r.MonitorID, r.Status)
		}
		if _, err := pool.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	args = args[:1]
	args[0] = "up"
	for _, id := range in.ids {
		args = append(args, id)
	}
	update := bindSQL("UPDATE monitors SET last_status=? WHERE id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(in.ids)), ",")+")", pg)
	_, err := pool.ExecContext(ctx, update, args...)
	return err
}

// ingestionClients separates callback policy and ID retrieval from the direct import.
var ingestionClients = []string{"sql", "gorm", "gorm_maps", "callbacks", "direct", "exact", "native", "native_exact"}

// check validates ownership before the caller rolls back both writes.
func (in ingestion) check(t *testing.T, tx *gorm.DB, api string) {
	t.Helper()
	var rows []check
	if err := tx.Where("status = ?", "up").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	owners := make(map[int64]int64, len(rows))
	counts := make(map[int64]int)
	for _, row := range rows {
		owners[row.ID] = row.MonitorID
		counts[row.MonitorID]++
	}
	if len(rows) != len(in.rows) {
		t.Fatal(api, len(rows))
	}
	for _, id := range in.ids {
		if counts[id] != len(in.rows)/len(in.ids) {
			t.Fatal(api, id, counts[id])
		}
	}
	for i, r := range in.rows {
		switch api {
		case "native_exact":
			id := in.generated[i].ID
			if owners[id] != r.MonitorID {
				t.Fatal(api, i, id)
			}
			delete(owners, id)
		case "exact":
			if owners[r.ID] != r.MonitorID {
				t.Fatal(api, i, r.ID)
			}
			delete(owners, r.ID)
		case "gorm":
			if owners[in.native[i].ID] != r.MonitorID {
				t.Fatal(api, i)
			}
			delete(owners, in.native[i].ID)
		default:
			if r.ID != 0 || in.generated[i].ID != 0 {
				t.Fatal(api, i, r.ID)
			}
		}
	}
	var n int64
	if err := tx.Model(&monitor{}).Where("last_status = ?", "up").Count(&n).Error; err != nil || n != seedRows {
		t.Fatal(api, n, err)
	}
}

// TestAtomicIngestion verifies monitor ownership, ID policy and both sides of caller rollback.
func TestAtomicIngestion(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db := writeFixture(t, d).WithContext(t.Context())
			abort := errors.New("caller rollback")
			for _, api := range ingestionClients {
				in := newIngestion()
				err := db.Transaction(func(tx *gorm.DB) error {
					if err := in.record(tx, api); err != nil {
						return err
					}
					in.check(t, tx, api)
					return abort
				})
				if !errors.Is(err, abort) {
					t.Fatal(api, err)
				}
				for _, query := range []string{"SELECT COUNT(*) FROM checks WHERE status='up'", "SELECT COUNT(*) FROM monitors WHERE last_status='up'"} {
					var n int
					if err := db.Raw(query).Row().Scan(&n); err != nil || n != 0 {
						t.Fatal(api, n, err)
					}
				}
			}
		})
	}
}

// BenchmarkAtomicIngestion measures 2,048 checks and 128 status updates including nested transaction control.
func BenchmarkAtomicIngestion(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, api := range ingestionClients {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				db := writeFixture(b, d).WithContext(b.Context())
				in := newIngestion()
				if err := db.SavePoint("sample").Error; err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if err := in.record(db, api); err != nil {
						b.Fatal(err)
					}
					b.StopTimer()
					if err := db.RollbackTo("sample").Error; err != nil {
						b.Fatal(err)
					}
					for i := range in.rows {
						in.rows[i].ID = 0
						in.native[i].ID = 0
						in.generated[i].ID = 0
					}
					b.StartTimer()
				}
			})
		}
	}
}

// TestRetainedBatch verifies callback-visible state before and after a caller savepoint fails.
func TestRetainedBatch(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db := writeFixture(t, d)
			type ctxKey struct{}
			ctx := context.WithValue(t.Context(), ctxKey{}, "ingest")
			var retained []map[string]any
			var calls int
			fail := errors.New("reject second batch")
			if err := db.Callback().Create().Before("gorm:create").Register("observe:records", func(tx *gorm.DB) {
				calls++
				values, ok := tx.Statement.Dest.(*[]map[string]any)
				if !ok {
					t.Fatalf("unexpected callback input %T", tx.Statement.Dest)
				}
				if tx.Statement.Model != tx.Statement.Dest {
					t.Fatal("callback model and destination no longer share the same batch")
				}
				if tx.Statement.Context.Value(ctxKey{}) != "ingest" {
					t.Fatal("lost context")
				}
				switch calls {
				case 1:
					if len(*values) != 128 {
						t.Fatal(len(*values))
					}
					retained = *values
					retained[0]["status"] = "mutated"
				case 2:
					var seen int
					if err := tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT COUNT(*) FROM checks WHERE status='mutated'").Row().Scan(&seen); err != nil || seen != 1 {
						t.Fatal(seen, err)
					}

					if (*values)[0]["status"] != "128" || retained[0]["status"] != "mutated" {
						t.Fatal("batch aliased", retained[0], (*values)[0])
					}
					tx.AddError(fail)
				case 3:
					(*values)[0]["status"] = "after"
				}
			}); err != nil {
				t.Fatal(err)
			}
			rows := make([]uptime.Check, 129)
			for i := range rows {
				rows[i] = uptime.Check{Status: fmt.Sprint(i), MonitorID: 1}
			}
			q := uptime.Check{}.Query(db)
			if err := q.InsertManyWithoutIDs(ctx, rows); !errors.Is(err, fail) || calls != 2 {
				t.Fatal(calls, err)
			}
			if n, err := q.Where("status=?", "mutated").Count(ctx); err != nil || n != 0 {
				t.Fatal(err, n)
			}
			if err := q.InsertManyWithoutIDs(ctx, rows[:1]); err != nil {
				t.Fatal(err)
			}
			if n, err := q.Where("status=?", "after").Count(ctx); err != nil || n != 1 {
				t.Fatal(err, n)
			}
			if retained[0]["status"] != "mutated" || rows[0].Status != "0" {
				t.Fatal(retained[0], rows[0])
			}
		})
	}
}
