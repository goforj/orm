package benchmarks

import (
	"database/sql"
	"os"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/goforj/orm/native"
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
					c = native.MySQLBatchConnector(c)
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
