package catalog

import (
	"os"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// openCatalog connects each generated consumer test to the migrated fixture.
func openCatalog(t *testing.T) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector = sqlite.Open(os.Getenv("ORM_KEY_SQLITE"))
	switch os.Getenv("ORM_TEST_DRIVER") {
	case "mysql":
		driver = mysql.Open(os.Getenv("ORM_MYSQL_DSN"))
	case "postgres":
		driver = postgres.Open(os.Getenv("ORM_POSTGRES_DSN"))
	}
	db, err := gorm.Open(driver)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return db
}
