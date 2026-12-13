package benchmarks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// workloadPool counts driver calls across all connections, including concurrent reads.
type workloadPool struct {
	*sql.DB
	statements, commits atomic.Int64
}

// QueryContext counts ORM lookups and SQL reads using Rows.
func (p *workloadPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p.statements.Add(1)
	return p.DB.QueryContext(ctx, query, args...)
}

// QueryRowContext counts direct single-row lookups.
func (p *workloadPool) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	p.statements.Add(1)
	return p.DB.QueryRowContext(ctx, query, args...)
}

// ExecContext catches writes outside the expected transaction.
func (p *workloadPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	p.statements.Add(1)
	return p.DB.ExecContext(ctx, query, args...)
}

// BeginTx keeps transaction calls visible to the same counters as pool reads.
func (p *workloadPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &workloadTx{tx, p}, nil
}

// workloadTx isolates committed work from fixture setup and verification.
type workloadTx struct {
	*sql.Tx
	pool *workloadPool
}

// ExecContext includes the statement inside each transaction.
func (tx *workloadTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx.pool.statements.Add(1)
	return tx.Tx.ExecContext(ctx, query, args...)
}

// QueryContext includes any rows read back by the write path.
func (tx *workloadTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	tx.pool.statements.Add(1)
	return tx.Tx.QueryContext(ctx, query, args...)
}

// QueryRowContext includes single-value reads inside the transaction.
func (tx *workloadTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	tx.pool.statements.Add(1)
	return tx.Tx.QueryRowContext(ctx, query, args...)
}

// Commit counts only successful commits.
func (tx *workloadTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	tx.pool.commits.Add(1)
	return nil
}

// counterRow uses assigned keys so each client can import without retrieving identities.
type counterRow struct {
	ID   string
	Hits int64
}

// counterQuery matches the generated model query shape.
type counterQuery struct {
	orm.Query[counterRow, string, counterQuery]
}

// workloadFixture makes a private table reachable from all four connections.
func workloadFixture(t testing.TB, d gorm.Dialector) (*gorm.DB, *workloadPool, string) {
	t.Helper()
	if d.Name() == "sqlite" {
		d = sqlite.Open(filepath.Join(t.TempDir(), "bench.db"))
	}
	db, err := gorm.Open(d, &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(4)
	name := "bench_" + strings.ToLower(rand.Text())
	if _, err := pool.Exec("CREATE TABLE " + name + " (id VARCHAR(32) PRIMARY KEY, hits BIGINT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec("DROP TABLE " + name); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec("INSERT INTO " + name + " VALUES ('seed', 1)"); err != nil {
		t.Fatal(err)
	}
	p := &workloadPool{DB: pool}
	db.Statement.ConnPool = p
	return db, p, name
}

// workloadClient exposes comparable operations on one private table.
type workloadClient struct {
	setup  func()
	lookup func() (counterRow, error)
	add    func() error
	insert func([]counterRow) error
}

// newWorkloadClient prepares static SQL and model metadata outside the timed loop.
func newWorkloadClient(ctx context.Context, db *gorm.DB, p *workloadPool, name, api string) workloadClient {
	switch api {
	case "sql":
		bind := func(s string) string { return bindSQL(s, db.Name() == "postgres") }
		selectOne := bind("SELECT id,hits FROM " + name + " WHERE id=? LIMIT 1")
		update := bind("UPDATE " + name + " SET hits=hits+? WHERE id=?")
		insert := bind("INSERT INTO " + name + " (id,hits) VALUES " + strings.TrimSuffix(strings.Repeat("(?,?),", batchSize), ","))
		write := func(query string, args ...any) error {
			conn, err := p.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			tx := conn.(*workloadTx)
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return err
			}
			return tx.Commit()
		}
		var plan struct {
			query string
			id    string
		}
		return workloadClient{
			setup: func() {
				plan.query, plan.id = selectOne, "seed"
				runtime.KeepAlive(plan)
			},
			lookup: func() (counterRow, error) {
				var row counterRow
				err := p.QueryRowContext(ctx, selectOne, "seed").Scan(&row.ID, &row.Hits)
				return row, err
			},
			add: func() error { return write(update, 1, "seed") },
			insert: func(rows []counterRow) error {
				args := make([]any, 0, len(rows)*2)
				for _, row := range rows {
					args = append(args, row.ID, row.Hits)
				}
				return write(insert, args...)
			},
		}
	case "gorm":
		var plan *gorm.DB
		return workloadClient{
			setup: func() {
				plan = db.Table(name).Where("id = ?", "seed")
				runtime.KeepAlive(plan)
			},
			lookup: func() (counterRow, error) {
				var row counterRow
				err := db.WithContext(ctx).Table(name).Where("id = ?", "seed").Take(&row).Error
				return row, err
			},
			add: func() error {
				return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					return tx.Table(name).Where("id = ?", "seed").UpdateColumn("hits", gorm.Expr("hits + ?", 1)).Error
				})
			},
			insert: func(rows []counterRow) error {
				return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return tx.Table(name).Create(&rows).Error })
			},
		}
	default:
		query := prepareCounter(name)
		var plan counterQuery
		return workloadClient{
			setup: func() {
				plan = query(db).WhereID("seed")
				runtime.KeepAlive(plan)
			},
			lookup: func() (counterRow, error) { return query(db).ByID(ctx, "seed") },
			add: func() error {
				return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					_, err := query(tx).WhereID("seed").Add(ctx, "hits", 1)
					return err
				})
			},
			insert: func(rows []counterRow) error { return query(db).InsertManyWithoutIDs(ctx, rows) },
		}
	}
}

// prepareCounter shares the assigned key and counter mapping between concurrent workloads.
func prepareCounter(name string) func(*gorm.DB) counterQuery {
	return orm.PrepareQuery[counterQuery](func(db *gorm.DB) orm.Table[counterRow, string] {
		t := orm.Model(db, name, "id", func(r *counterRow) *string { return &r.ID })
		orm.Field(t, "hits", func(r *counterRow) *int64 { return &r.Hits })
		return t
	})
}

// importRows builds a fresh batch with unique assigned keys for each committed import.
func importRows(i int) []counterRow {
	rows := make([]counterRow, batchSize)
	for j := range rows {
		rows[j] = counterRow{strconv.Itoa(i*batchSize + j), 1}
	}
	return rows
}

// TestWorkload checks the statement budget and committed results outside benchmark runs.
func TestWorkload(t *testing.T) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj"} {
			t.Run(d.Name()+"/"+api, func(t *testing.T) {
				db, p, name := workloadFixture(t, d)
				c := newWorkloadClient(t.Context(), db, p, name, api)
				c.setup()
				const workers, reads = 4, 16
				var wg sync.WaitGroup
				for range workers {
					wg.Go(func() {
						for range reads {
							if row, err := c.lookup(); err != nil || row != (counterRow{"seed", 1}) {
								t.Error(row, err)
								return
							}
						}
					})
				}
				wg.Wait()
				if err := c.add(); err != nil {
					t.Fatal(err)
				}
				if err := c.insert(importRows(0)); err != nil {
					t.Fatal(err)
				}
				if row, err := c.lookup(); err != nil || row != (counterRow{"seed", 2}) {
					t.Fatal(row, err)
				}
				checkWorkload(t, p, name, workers*reads+3, 2, 1+batchSize, 2+batchSize)
			})
		}
	}
}

// checkWorkload verifies persisted changes without charging verification SQL to the client.
func checkWorkload(t testing.TB, p *workloadPool, name string, statements, commits, rows, hits int64) {
	t.Helper()
	var count, total int64
	if err := p.DB.QueryRow("SELECT COUNT(*),SUM(hits) FROM "+name).Scan(&count, &total); err != nil {
		t.Fatal(err)
	}
	if count != rows || total != hits || p.statements.Load() != statements || p.commits.Load() != commits {
		t.Fatalf("rows %d/%d, hits %d/%d, statements %d/%d, commits %d/%d", count, rows, total, hits, p.statements.Load(), statements, p.commits.Load(), commits)
	}
}

// BenchmarkWorkload includes transaction boundaries and uses independent connections for parallel reads.
func BenchmarkWorkload(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, op := range []string{"setup", "lookup", "parallel", "commit", "import"} {
			for _, api := range []string{"sql", "gorm", "goforj"} {
				b.Run(fmt.Sprintf("db=%s/op=%s/api=%s", d.Name(), op, api), func(b *testing.B) {
					measureWorkload(b, d, op, api)
				})
			}
		}
	}
}

// measureWorkload warms the schema and checks each result against its operation budget.
func measureWorkload(b *testing.B, d gorm.Dialector, op, api string) {
	db, p, name := workloadFixture(b, d)
	c := newWorkloadClient(b.Context(), db, p, name, api)
	read := func() {
		if r, err := c.lookup(); err != nil || r != (counterRow{"seed", 1}) {
			b.Error(r, err)
		}
	}
	read()
	p.statements.Store(0)
	b.ReportAllocs()
	if op == "parallel" {
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				read()
			}
		})
		b.StopTimer()
	} else {
		i := 0
		for b.Loop() {
			switch op {
			case "setup":
				c.setup()
			case "lookup":
				read()
			case "commit":
				if err := c.add(); err != nil {
					b.Fatal(err)
				}
			case "import":
				if err := c.insert(importRows(i)); err != nil {
					b.Fatal(err)
				}
			}
			i++
		}
	}
	n := int64(b.N)
	statements, commits, rows, hits := n, int64(0), int64(1), int64(1)
	switch op {
	case "setup":
		statements = 0
	case "commit":
		commits = n
		hits += n
	case "import":
		commits = n
		rows += n * batchSize
		hits = rows
	}
	checkWorkload(b, p, name, statements, commits, rows, hits)
	b.ReportMetric(float64(p.statements.Load())/float64(n), "statements/op")
	b.ReportMetric(float64(p.commits.Load())/float64(n), "commits/op")
}
