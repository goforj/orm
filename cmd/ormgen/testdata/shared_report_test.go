package reports

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestDeliveryCounts verifies one method signature and driver-specific placeholders.
func TestDeliveryCounts(t *testing.T) {
	for _, engine := range []string{"sqlite", os.Getenv("ORM_TEST_DRIVER")} {
		driver := map[string]string{"sqlite": sqlite.DriverName, "mysql": "mysql", "postgres": "pgx"}[engine]
		pool, err := sql.Open(driver, os.Getenv("ORM_DATABASE_"+strings.ToUpper(engine)))
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		db := orm.Open(pool, orm.Config{Dialect: orm.Dialect(engine)})
		var eventID int64 = 7
		day := time.Date(2026, 1, 1, 23, 30, 0, 0, time.FixedZone("west", -8*3600))
		rows, err := db.Query[Board]().DeliveryCounts(t.Context(), eventID, day)
		if err != nil || len(rows) != 1 || rows[0].EventID != eventID || rows[0].Total != 2 {
			t.Fatal(engine, rows, err)
		}
	}
}
