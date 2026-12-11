package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestStringKeys compiles a consumer against the same real tables used for key discovery.
func TestStringKeys(t *testing.T) {
	sqlitePath := filepath.Join(t.TempDir(), "keys.db")
	t.Setenv("ORM_KEY_SQLITE", sqlitePath)
	drivers := []gorm.Dialector{sqlite.Open(sqlitePath)}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		drivers = append(drivers, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		drivers = append(drivers, mysql.Open(dsn))
	}
	for _, d := range drivers {
		t.Run(d.Name(), func(t *testing.T) { checkStringKeys(t, d) })
	}
}

// checkStringKeys exercises both a natural key and a UUID key mapped to an ordinary Go string.
func checkStringKeys(t *testing.T, d gorm.Dialector) {
	db, err := gorm.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	dir := filepath.Join(t.TempDir(), "catalog")
	prefix := fmt.Sprintf("orm_keys_%d_", time.Now().UnixNano())
	uuid := "VARCHAR(36)"
	if d.Name() == "postgres" {
		uuid = "UUID"
	}
	for _, spec := range []struct{ name, table, ddl string }{
		{"Device", prefix + "devices", "slug VARCHAR(64) PRIMARY KEY NOT NULL, label VARCHAR(64) NOT NULL UNIQUE"},
		{"Event", prefix + "events", "event_key " + uuid + " PRIMARY KEY NOT NULL, device_id VARCHAR(64) NOT NULL REFERENCES " + prefix + "devices(slug)"},
	} {
		if err := db.Exec("CREATE TABLE " + spec.table + " (" + spec.ddl + ")").Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Exec("DROP TABLE " + spec.table).Error; err != nil {
				t.Error(err)
			}
		})
		if err := scaffold(db, dir, spec.table, spec.name); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "device.go")
	code, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The explicit declaration also exercises logical foreign keys on engines without a catalog constraint.
	src := regexp.MustCompile(`(?m)^(\s*ID\s+)string\b`).ReplaceAllString(string(code), "${1}DeviceID")
	src += "\n// DeviceID identifies a device by its public slug.\ntype DeviceID string\n"
	src = strings.Replace(src, "package catalog", "package catalog\nimport \"github.com/goforj/orm\"", 1)
	src += "\nfunc (Device) Relationships(r orm.Relationships){r.HasMany(Event{}.DeviceID)}\n"
	if err := os.WriteFile(path, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	eventFile := filepath.Join(dir, "event.go")
	event, err := os.ReadFile(eventFile)
	if err != nil {
		t.Fatal(err)
	}
	event = regexp.MustCompile(`(?m)^(\s*DeviceID\s+)string\b`).ReplaceAll(event, []byte("${1}DeviceID"))
	if err := os.WriteFile(eventFile, event, 0644); err != nil {
		t.Fatal(err)
	}
	if err := syncMappings(db, dir, true); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/stringkeys/model_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model_test.go"), fixture, 0644); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, dir, d.Name())
}

// TestKeyDiagnostics reports schema conflicts before creating a model file.
func TestKeyDiagnostics(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, tc := range []struct{ table, ddl, want string }{
		{"conflicts", "slug TEXT PRIMARY KEY, id INTEGER", "conflicts with the model ID"},
		{"bad_keys", "id REAL PRIMARY KEY", "integer or string primary key"},
		{"keyless", "slug TEXT", "single primary key"},
	} {
		if err := db.Exec("CREATE TABLE " + tc.table + " (" + tc.ddl + ")").Error; err != nil {
			t.Fatal(err)
		}
		if err := scaffold(db, t.TempDir(), tc.table, "Probe"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.table, err)
		}
	}
	if err := db.Exec("CREATE TABLE events(id INTEGER PRIMARY KEY, device_id INTEGER NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	child := &model{Name: "Event", SQL: "events", ExplicitKeys: map[string]string{"DeviceID": "string"}}
	if err := resolveDeclaredKeys(db, child); err == nil || !strings.Contains(err.Error(), "must be text") {
		t.Fatal(err)
	}
	parent := &model{Name: "Device", SQL: "devices", Key: "string"}
	if _, err := declaredKeys(db, child, []declaredLink{{parent: parent, key: "DeviceID", name: "Events"}}, nil); err == nil || !strings.Contains(err.Error(), "must be text") {
		t.Fatal(err)
	}
}
