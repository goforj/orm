package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// TestNamedSQLApp compiles and runs a generated consumer against the migrated driver.
func TestNamedSQLApp(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	testCatalog(t, func(t *testing.T, db *gorm.DB) {
		root := filepath.Join(t.TempDir(), "native")
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		prefix := fmt.Sprintf("orm_sql_%d_", time.Now().UnixNano())
		for table, ddl := range map[string]string{
			"people": "id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL, team_id BIGINT, payload TEXT NOT NULL",
			"teams":  "id BIGINT NOT NULL PRIMARY KEY, title TEXT NOT NULL, labels TEXT NOT NULL",
		} {
			if err := db.Exec("CREATE TABLE " + prefix + table + " (" + ddl + ")").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Exec("DROP TABLE " + prefix + table).Error; err != nil {
					t.Error(err)
				}
			})
		}
		dialect := db.Name()
		cast := "INTEGER"
		if dialect == "mysql" {
			cast = "SIGNED"
		}
		for _, file := range []string{"models.go", "person.sql", "dashboard.sql", "app_test.go"} {
			data, err := os.ReadFile(filepath.Join("testdata", "namedsql", file))
			if err != nil {
				t.Fatal(err)
			}
			src := strings.NewReplacer("fixture_", prefix, "RANK_TYPE", cast).Replace(string(data))
			if err := os.WriteFile(filepath.Join(root, file), []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, check := range []bool{false, true} {
			if err := runSync(testCatalogDB(db), root, false, syncOutput{native: true, check: check}); err != nil {
				t.Fatal(err)
			}
		}
		runGeneratedApp(t, root, dialect)
	})
}
