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
		if err := os.MkdirAll(filepath.Join(root, "payload"), 0700); err != nil {
			t.Fatal(err)
		}
		prefix := fmt.Sprintf("orm_sql_%d_", time.Now().UnixNano())
		dialect := db.Name()
		binary := "BLOB"
		if dialect == "postgres" {
			binary = "BYTEA"
		}
		files := []string{"models.go", "person.sql", "team.sql", "review.sql", "dashboard.sql", "app_test.go", "payload/data.go"}
		tables := map[string]string{
			"tokens":  fmt.Sprintf("person_id BIGINT NOT NULL, token %s NOT NULL, extra %s", binary, binary),
			"reviews": "id BIGINT NOT NULL PRIMARY KEY, created_at TIMESTAMP NOT NULL, day DATE NOT NULL, alternate DATE, published BOOLEAN NOT NULL, approved BOOLEAN",
			"people":  "id BIGINT NOT NULL PRIMARY KEY, name TEXT NOT NULL, team_id BIGINT, payload TEXT NOT NULL",
			// Physical order differs from Team's binding, including the stored field and primary key.
			"teams": "labels TEXT NOT NULL, id BIGINT NOT NULL PRIMARY KEY, title TEXT NOT NULL, secret TEXT NOT NULL, note TEXT, profile TEXT, badges TEXT NOT NULL, address TEXT NOT NULL, metadata TEXT NOT NULL, office TEXT NOT NULL",
		}
		if dialect == "sqlite" {
			// SQLite preserves the declared BOOLEAN type in the catalog.
			tables["signals"] = "id INTEGER PRIMARY KEY, active BOOLEAN NOT NULL"
			files = append(files, "signals.sql", "signals_test.go")
		}
		for table, ddl := range tables {
			if err := db.Exec("CREATE TABLE " + prefix + table + " (" + ddl + ")").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Exec("DROP TABLE " + prefix + table).Error; err != nil {
					t.Error(err)
				}
			})
		}
		if err := db.Exec("INSERT INTO " + prefix + "reviews (id, created_at, day, published, approved) VALUES (1,'2026-01-01 12:00:00','2026-01-01',TRUE,FALSE), (2,'2026-01-03 12:00:00','2026-01-03',FALSE,NULL)").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO "+prefix+"tokens (person_id,token,extra) VALUES (1,?,?)", []byte("a"), []byte("b")).Error; err != nil {
			t.Fatal(err)
		}
		cast, textCast := "INTEGER", "TEXT"
		if dialect == "mysql" {
			cast, textCast = "SIGNED", "CHAR"
		}
		for _, file := range files {
			data, err := os.ReadFile(filepath.Join("testdata", "namedsql", file))
			if err != nil {
				t.Fatal(err)
			}
			src := strings.NewReplacer("fixture_", prefix, "RANK_TYPE", cast, "TEXT_TYPE", textCast).Replace(string(data))
			if file == "person.sql" {
				file = prefix + "people.sql"
			}
			if err := os.WriteFile(filepath.Join(root, file), []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, check := range []bool{false, true} {
			if err := runSync(testCatalogDB(db), root, false, syncOutput{native: true, check: check}); err != nil {
				t.Fatal(err)
			}
		}
		// A complete row on the nullable side of a join needs a pointer.
		// Check the driver's sqlc metadata before the consumer runs Details.
		path := filepath.Join(root, prefix+"people.sql")
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		type invalidRead struct{ sql, want string }
		cases := []invalidRead{
			{"SELECT p.* FROM fixture_teams t LEFT JOIN fixture_people p ON p.team_id=t.id", "Person has a nullable key in this result. Use sqlc.embed(p)"},
			{"SELECT p.id, other.name, p.team_id, p.payload FROM fixture_people p JOIN fixture_people other ON p.id <> other.id", "cannot map Person to one source row"},
			{"SELECT * FROM fixture_people UNION ALL SELECT p.* FROM fixture_teams t LEFT JOIN fixture_people p ON p.team_id=t.id", "cannot map Person to one source row in every set branch"},
			{"SELECT id, name AS label FROM fixture_people UNION ALL SELECT id, id FROM fixture_people", "incompatible result types"},
			{"SELECT id, payload FROM fixture_people UNION ALL SELECT id, name FROM fixture_people", "same stored field"},
		}
		if dialect == "postgres" {
			cases = append(cases, invalidRead{"SELECT p.id, p.name, p.team_id, p.payload FROM fixture_people AS p(team_id, name, id, payload)", "cannot map Person to one source row"})
		}
		for _, tc := range cases {
			query := "-- name: TeamMembers :many\n" + strings.ReplaceAll(tc.sql, "fixture_", prefix) + ";"
			if err := os.WriteFile(path, []byte(query), 0600); err != nil {
				t.Fatal(err)
			}
			if err := runSync(testCatalogDB(db), root, false, syncOutput{native: true, check: true}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		}
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		runGeneratedApp(t, root, dialect)
	})
}
