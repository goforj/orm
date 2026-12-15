package benchmarks

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	gormmysql "gorm.io/driver/mysql"
)

// BenchmarkMySQLKeys holds transaction scope and key publication constant across connectors.
func BenchmarkMySQLKeys(b *testing.B) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		b.Skip("requires disposable MySQL")
	}
	for _, mode := range []string{"plain", "configured", "batch"} {
		for _, work := range []string{"insert32", "ingest2048"} {
			b.Run(work+"/"+mode, func(b *testing.B) {
				cfg, err := mysql.ParseDSN(dsn)
				if err != nil {
					b.Fatal(err)
				}
				cfg.MultiStatements = mode != "plain"
				cfg.InterpolateParams = mode != "plain"
				c, err := mysql.NewConnector(cfg)
				if err != nil {
					b.Fatal(err)
				}
				if mode == "batch" {
					c = orm.MySQLBatchConnector(c)
				}
				pool := sql.OpenDB(c)
				db := writeFixture(b, gormmysql.New(gormmysql.Config{Conn: pool})).WithContext(b.Context())
				in := newIngestion()
				client := nativeClient(b.Context(), db)
				if err := db.SavePoint("sample").Error; err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if work == "insert32" {
						id, err := client.bulkInsert()
						if err != nil || id == 0 {
							b.Fatal(id, err)
						}
					} else if err := in.record(db, "native_exact"); err != nil {
						b.Fatal(err)
					}
					b.StopTimer()
					if err := db.RollbackTo("sample").Error; err != nil {
						b.Fatal(err)
					}
					for i := range in.generated {
						in.generated[i].ID = 0
					}
					b.StartTimer()
				}
			})
		}
	}
}

// BenchmarkMySQLChecks measures generated keys on a shared InnoDB table
// with repeated inputs and no unique column other than the primary key.
func BenchmarkMySQLChecks(b *testing.B) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		b.Skip("requires disposable MySQL")
	}
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	table := "checks_" + strings.ToLower(rand.Text())
	if _, err := pool.Exec("CREATE TABLE " + table + " (id BIGINT AUTO_INCREMENT PRIMARY KEY, monitor_id BIGINT NOT NULL, status VARCHAR(40) NOT NULL) ENGINE=InnoDB"); err != nil {
		b.Fatal(err)
	}
	defer pool.Exec("DROP TABLE " + table)
	db := orm.Open(pool, orm.Config{Dialect: orm.MySQL, Table: func(string, string) (string, error) { return table, nil }})
	for _, size := range []int{32, 128, 257} {
		b.Run(fmt.Sprintf("rows=%d", size), func(b *testing.B) {
			tx, err := pool.BeginTx(b.Context(), nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			count := func() int {
				var name string
				var n int
				if err := tx.QueryRow("SHOW SESSION STATUS LIKE 'Com_insert'").Scan(&name, &n); err != nil {
					b.Fatal(err)
				}
				return n
			}
			q := db.BindTx(tx).Query[dashboard.Check]()
			rows := make([]dashboard.Check, size)
			for i := range rows {
				rows[i] = dashboard.Check{MonitorID: int64(i%7 + 1), Status: fmt.Sprint(i % 3)}
			}
			if _, err := tx.Exec("SAVEPOINT sample"); err != nil {
				b.Fatal(err)
			}
			start := count()
			b.ReportAllocs()
			for b.Loop() {
				if err := q.InsertMany(b.Context(), rows); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				if _, err := tx.Exec("ROLLBACK TO SAVEPOINT sample"); err != nil {
					b.Fatal(err)
				}
				for i := range rows {
					if rows[i].ID == 0 {
						b.Fatal("missing key", i)
					}
					rows[i].ID = 0
				}
				b.StartTimer()
			}
			b.ReportMetric(float64(count()-start)/float64(b.N), "inserts/op")
		})
	}
}
