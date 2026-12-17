package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goforj.dev/sqlite/gorm"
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
			if err := scaffold(testCatalogDB(db), dir, table, spec.name); err != nil {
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

// TestBelongsTo checks an unconstrained owner and a unique nullable foreign key to the same table.
func TestBelongsTo(t *testing.T) {
	testCatalog(t, func(t *testing.T, db *gorm.DB) {
		dir := filepath.Join(t.TempDir(), "catalog")
		prefix := fmt.Sprintf("orm_owner_%d_", time.Now().UnixNano())
		for _, spec := range []struct{ name, table, ddl string }{
			{"User", "users", "id INTEGER PRIMARY KEY"},
			{"Device", "devices", "id INTEGER PRIMARY KEY, created_by INTEGER NOT NULL, reviewer_id INTEGER UNIQUE, FOREIGN KEY (reviewer_id) REFERENCES " + prefix + "users(id)"},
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
			if err := scaffold(testCatalogDB(db), dir, table, spec.name); err != nil {
				t.Fatal(err)
			}
		}
		read := func(file string) string {
			t.Helper()
			b, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		user := read("user.go")
		for _, file := range []string{"owners.go", "owners_test.go"} {
			code, err := os.ReadFile(filepath.Join("testdata", "owners", file))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), code, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := syncModels(db, dir); err != nil {
			t.Fatal(err)
		}
		if err := runSync(testCatalogDB(db), dir, true, syncOutput{check: true}); err != nil {
			t.Fatal(err)
		}
		if user != read("user.go") || strings.Contains(read("queries_gen.go"), "WithDevice") {
			t.Fatal("sync added a reverse navigation")
		}
		runCatalog(t, dir, db.Name())
	})
}

// TestOwnerMigration checks stale reverse field removal and keeps failed syncs atomic.
func TestOwnerMigration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "catalog")
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "migration.db")))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, table := range []struct{ name, sql, ddl string }{
		{"User", "users", "id INTEGER PRIMARY KEY"},
		{"Device", "devices", "id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id)"},
	} {
		if err := db.Exec("CREATE TABLE " + table.sql + " (" + table.ddl + ")").Error; err != nil {
			t.Fatal(err)
		}
		if err := scaffold(testCatalogDB(db), dir, table.sql, table.name); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "roles.go")
	write := func(body string) {
		t.Helper()
		src := "package catalog\nimport \"goforj.dev/orm/gorm\"\nfunc (d Device) Relationships(r orm.Relations){" + body + "}\n"
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	bindings := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := syncMappings(db, dir, true); err != nil {
		t.Fatal(err)
	}
	before := bindings()
	if !strings.Contains(before, "WithDevices") {
		t.Fatal("missing catalog navigation")
	}
	const declaration = "r.BelongsTo(User{},d.UserID)"
	for _, tc := range []struct{ body, want string }{
		{declaration + ";" + declaration, "Device.User conflicts"},
		{"r.BelongsTo(Device{},d.UserID)", "Device.User conflicts"},
		{"r.BelongsTo(User{},d.MissingID)", "Device.Missing needs Device.MissingID"},
		{"r.BelongsTo(User{},d.UserID,d.ID)", "ambiguous Device.ID"},
	} {
		write(tc.body)
		if err := syncModels(db, dir); err == nil || !strings.Contains(err.Error(), tc.want) || bindings() != before {
			t.Fatal(tc, err)
		}
	}
	write(declaration)
	if err := syncModels(db, dir); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bindings(), "WithDevices") || !strings.Contains(bindings(), "WithUser") {
		t.Fatal("unexpected role methods")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syncMappings(db, dir, true); err != nil || bindings() != before {
		t.Fatal("catalog inference did not round trip", err)
	}
}

// TestNativeKeys compiles mappings from a migrated schema and exercises actual key writes.
func TestNativeKeys(t *testing.T) {
	testCatalog(t, func(t *testing.T, db *gorm.DB) {
		dir := filepath.Join(t.TempDir(), "native")
		prefix := fmt.Sprintf("native_%d_", time.Now().UnixNano())
		identity := "INTEGER PRIMARY KEY"
		body := "title TEXT NOT NULL,summary TEXT,body TEXT NOT NULL"
		switch db.Name() {
		case "mysql":
			identity = "BIGINT PRIMARY KEY AUTO_INCREMENT"
			body = "title TINYTEXT NOT NULL,summary MEDIUMTEXT,body LONGTEXT NOT NULL"
		case "postgres":
			identity = "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
		}
		for _, spec := range []struct{ name, ddl string }{
			{"Article", "id " + identity + ", " + body},
			{"Owner", "owner_id BIGINT PRIMARY KEY DEFAULT 7, name VARCHAR(40) NOT NULL"},
			{"Entry", "message TEXT NOT NULL, source BIGINT, FOREIGN KEY(source) REFERENCES " + prefix + "owner(owner_id)"},
			{"External", "id BIGINT PRIMARY KEY, name VARCHAR(40) NOT NULL"},
			{"Sample", "build_id VARCHAR(36) NOT NULL, sampled_on DATE NOT NULL, score BIGINT NOT NULL, PRIMARY KEY(build_id,sampled_on)"},
		} {
			table := prefix + strings.ToLower(spec.name)
			if err := db.Exec("CREATE TABLE " + table + " (" + spec.ddl + ")").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Exec("DROP TABLE " + table).Error; err != nil {
					t.Error(err)
				}
			})
			mode := ""
			if spec.name == "Entry" {
				mode = "append-only"
			}
			if err := scaffoldModel(testCatalogDB(db), dir, table, spec.name, mode); err != nil {
				t.Fatal(err)
			}
		}
		for _, check := range []bool{false, true} {
			if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, check: check}); err != nil {
				t.Fatal(err)
			}
		}
		fixture, err := os.ReadFile("testdata/native_keys_test.go")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "native_keys_test.go"), fixture, 0600); err != nil {
			t.Fatal(err)
		}
		runGeneratedApp(t, dir, db.Name())
	})
}
