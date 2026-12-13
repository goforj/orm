package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestMySQLSchema runs both generator commands against constraints visible in the selected database.
func TestMySQLSchema(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set ORM_MYSQL_DSN to test MySQL discovery")
	}
	t.Setenv("ORM_DATABASE", dsn)
	db, err := gorm.Open(mysql.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	root := t.TempDir()
	dir := filepath.Join(root, "monitoring")
	prefix := fmt.Sprintf("orm_%d_", time.Now().UnixNano())
	parent := prefix + "monitors"
	definitions := []struct{ name, table, columns string }{
		{"Monitor", parent, "label VARCHAR(100) NOT NULL"},
		{"Profile", prefix + "profiles", "monitor_id BIGINT UNIQUE, reviewed_at DATETIME(6), FOREIGN KEY (monitor_id) REFERENCES " + parent + "(id)"},
		{"Edge", prefix + "edges", "source_id BIGINT NOT NULL, target_id BIGINT NOT NULL"},
		{"Check", prefix + "checks", "probe_ref BIGINT NOT NULL"},
	}
	for _, def := range definitions {
		if err := db.Exec("CREATE TABLE " + def.table + " (id BIGINT PRIMARY KEY AUTO_INCREMENT, " + def.columns + ")").Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Exec("DROP TABLE " + def.table).Error; err != nil {
				t.Error(err)
			}
		})
		if err := schemaCommand("make:model", []string{"-driver", "mysql", "-dir", dir, "-name", def.name, "-table", def.table}); err != nil {
			t.Fatal(err)
		}
	}
	checkFile := filepath.Join(dir, "check.go")
	code, err := os.ReadFile(checkFile)
	if err != nil {
		t.Fatal(err)
	}
	code = bytes.Replace(code, []byte("ProbeRef int64"), []byte("MonitorID int64 //orm:column probe_ref"), 1)
	if err := os.WriteFile(checkFile, code, 0644); err != nil {
		t.Fatal(err)
	}
	monitorFile := filepath.Join(dir, "monitor.go")
	code, err = os.ReadFile(monitorFile)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.Replace(string(code), "package monitoring", "package monitoring\nimport \"github.com/goforj/orm/gorm\"", 1)
	source += "\nfunc (Monitor) Relationships(r orm.Relationships) { r.HasMany(Check{}.MonitorID); r.ManyToMany(Monitor{}, Edge{}.SourceID, Edge{}.TargetID, \"Peers\") }\n"
	if err := os.WriteFile(monitorFile, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	first := make(map[string][]byte)
	for pass := range 2 {
		if err := schemaCommand("sync", []string{"-driver", "mysql", "-dir", root, "-model-queries"}); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if pass == 1 && len(files) != len(first) {
			t.Fatal("generated file set changed")
		}
		for _, file := range files {
			data, err := os.ReadFile(filepath.Join(dir, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if pass == 1 && !bytes.Equal(first[file.Name()], data) {
				t.Fatalf("second sync changed %s", file.Name())
			}
			first[file.Name()] = data
		}
	}
	if !hasField(string(first["monitor.go"]), "Profile", "*Profile") || !hasField(string(first["monitor.go"]), "Checks", "[]Check") || !hasField(string(first["profile.go"]), "ReviewedAt", "*time.Time") {
		t.Fatal("missing unique, logical or timestamp mapping", string(first["monitor.go"]), string(first["profile.go"]))
	}
	testSource, err := os.ReadFile(filepath.Join("testdata", "mysql", "schema_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "schema_test.go"), testSource, 0644); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, root, "mysql")
}
