package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// testCatalog shares a real database between schema discovery and the compiled consumer.
func testCatalog(t *testing.T, check func(*testing.T, *gorm.DB)) {
	t.Helper()
	sqlitePath := filepath.Join(t.TempDir(), "catalog.db")
	t.Setenv("ORM_KEY_SQLITE", sqlitePath)
	drivers := []gorm.Dialector{sqlite.Open(sqlitePath)}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		drivers = append(drivers, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		drivers = append(drivers, mysql.Open(dsn))
	}
	for _, d := range drivers {
		t.Run(d.Name(), func(t *testing.T) {
			db, err := gorm.Open(d)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.Close() })
			check(t, db)
		})
	}
}

// runCatalog passes the same driver selection to the generated package.
func runCatalog(t *testing.T, dir, driver string) {
	t.Helper()
	source, err := os.ReadFile("testdata/catalog_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "catalog_test.go"), source, 0644); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, dir, driver)
}

// TestLabelPaths exercises an attributed join shared by two owner types.
func TestLabelPaths(t *testing.T) {
	testCatalog(t, func(t *testing.T, db *gorm.DB) {
		dir := filepath.Join(t.TempDir(), "catalog")
		prefix := fmt.Sprintf("orm_labels_%d_", time.Now().UnixNano())
		for _, spec := range []struct{ name, table, ddl string }{
			{"Project", "projects", "id INTEGER PRIMARY KEY"},
			{"Ticket", "tickets", "id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL"},
			{"Policy", "policies", "id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL UNIQUE"},
			{"Label", "labels", "id INTEGER PRIMARY KEY, name VARCHAR(64) NOT NULL"},
			{"Change", "changes", "id INTEGER PRIMARY KEY, owner_kind VARCHAR(16) NOT NULL, owner_id INTEGER NOT NULL, label_id INTEGER NOT NULL"},
			{"Assignment", "assignments", "owner_kind VARCHAR(16) NOT NULL, owner_id INTEGER NOT NULL, label_id INTEGER NOT NULL, priority INTEGER NOT NULL, PRIMARY KEY(owner_kind,owner_id,label_id)"},
		} {
			table := prefix + spec.table
			if err := db.Exec("CREATE TABLE " + table + " (" + spec.ddl + ")").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Exec("DROP TABLE " + table).Error; err != nil {
					t.Error(err)
				}
			})
			if err := scaffold(db, dir, table, spec.name); err != nil {
				t.Fatal(err)
			}
		}
		for _, file := range []string{"relationships.go", "labels_test.go"} {
			code, err := os.ReadFile(filepath.Join("testdata", "labels", file))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), code, 0644); err != nil {
				t.Fatal(err)
			}
		}
		sync := func() []byte {
			t.Helper()
			if err := syncMappings(db, dir, true); err != nil {
				t.Fatal(err)
			}
			code, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
			if err != nil {
				t.Fatal(err)
			}
			return code
		}
		if !bytes.Equal(sync(), sync()) {
			t.Fatal("repeated sync changed relationship bindings")
		}
		runCatalog(t, dir, db.Name())
	})
}
