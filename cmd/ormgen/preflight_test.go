package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite"
)

// TestSyncPreflight ensures a successful check means an application's bindings can still be used.
func TestSyncPreflight(t *testing.T) {
	root := t.TempDir()
	schema := filepath.Join(root, "app.sqlite")
	t.Setenv("ORM_DATABASE", schema)
	db, err := sql.Open(sqlite.DriverName, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE devices(id INTEGER PRIMARY KEY,Label TEXT NOT NULL, ignored TEXT)"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "models")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "device.go")
	const model = "package models\ntype Device struct{ID int64; Label string}\nfunc(Device)TableName()string{return \"devices\"}\n"
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(model)
	if err := schemaCommand("sync", []string{"-dir", dir}); err != nil {
		t.Fatal(err)
	}
	bindings := filepath.Join(dir, "queries_gen.go")
	original, err := os.ReadFile(bindings)
	if err != nil {
		t.Fatal(err)
	}
	write(model + "func local(){type Device struct {ID int64}}\n")
	if err := schemaCommand("sync", []string{"-check", "-dir", dir}); err != nil {
		t.Errorf("a function-local type changed the model: %v", err)
	}
	// A join-only alias must not change the base mapping or lose its SQL reader tag.
	alias := strings.Replace(model, "Label string", "Label string\nOwner string `db:\"owner_name,read\"` //orm:column -\n", 1)
	write(alias)
	if err := schemaCommand("sync", []string{"-check", "-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != alias {
		t.Fatal("changed the application alias", err)
	}
	softDelete := strings.Replace(alias, "package models", "package models\nimport \"goforj.dev/orm\"", 1)
	legacy := strings.Replace(model, "package models", "package models\nimport \"gorm.io/gorm\"", 1)
	legacy = strings.Replace(legacy, "Label string", "Label gorm.DeletedAt `db:\"label\"`", 1)
	write(legacy)
	if err := schemaCommand("sync", []string{"-native", "-dir", dir}); err == nil || !strings.Contains(err.Error(), "orm.DeletedAt") {
		t.Errorf("expected a soft deletion migration diagnostic, got %v", err)
	}
	if got, err := os.ReadFile(bindings); err != nil || !bytes.Equal(original, got) {
		t.Fatal("rejected legacy timestamp replaced working bindings", err)
	}
	for _, tc := range []struct{ src, want string }{
		{strings.Replace(alias, "//orm:column -", "//orm:column --", 1), "invalid or duplicate mapping"},
		{strings.Replace(softDelete, "Owner string", "Owner orm.DeletedAt", 1), "cannot ignore the soft deletion timestamp"},
		{model + "type DeviceQuery struct{}", "DeviceQuery"},
		{model + "var ormMappingDevice int", "ormMappingDevice"},
		{model + "func ormQueryDevice() {}", "ormQueryDevice"},
		{strings.Replace(model, "type Device", "//orm:columns\ntype Device", 1) + "type ormDeviceColumns struct{}", "ormDeviceColumns"},
		{strings.Replace(model, "Label string", "Label string\nOther string //orm:column label\n", 1), "Other"},
	} {
		write(tc.src)
		if err := schemaCommand("sync", []string{"-dir", dir}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %s, got %v", tc.want, err)
		}
		if got, err := os.ReadFile(bindings); err != nil || !bytes.Equal(original, got) {
			t.Fatal("rejected sync replaced working bindings", err)
		}
	}
	write(model)
	if _, err := db.Exec("ALTER TABLE devices DROP COLUMN label"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-check"}, {"-diff"}, nil} {
		if err := schemaCommand("sync", append(args, "-dir", dir)); err == nil || !strings.Contains(err.Error(), "devices.label") {
			t.Errorf("expected a missing column diagnostic, got %v", err)
		}
	}
}

// TestScaffoldFieldConflicts prevents creating models that cannot compile.
func TestScaffoldFieldConflicts(t *testing.T) {
	root := filepath.Join(t.TempDir(), "models")
	db, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct{ table, columns, want string }{
		{"things", "external_id TEXT,external__id TEXT", "ExternalID"},
		{"records", "table_name TEXT", "TableName"},
	} {
		if _, err := db.Exec("CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY," + tc.columns + ")"); err != nil {
			t.Fatal(err)
		}
		if err := scaffold(&catalog{dialect: "sqlite", query: db.Query}, root, tc.table, "Item"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %s, got %v", tc.want, err)
		}
		if _, err := os.Stat(filepath.Join(root, "item.go")); !os.IsNotExist(err) {
			t.Fatal("scaffold wrote an invalid model")
		}
	}
}

// TestNativePathCollision protects application declarations before a generated path is written.
func TestNativePathCollision(t *testing.T) {
	dir := t.TempDir()
	schema := filepath.Join(dir, "db.sqlite")
	t.Setenv("ORM_DATABASE", schema)
	db, err := sql.Open(sqlite.DriverName, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE devices(id INTEGER PRIMARY KEY); CREATE TABLE ports(id INTEGER PRIMARY KEY,device_id INTEGER NOT NULL REFERENCES devices(id))"); err != nil {
		t.Fatal(err)
	}
	source := []byte(`package models
type Device struct{ID int64}
func(Device)TableName()string{return "devices"}
type Port struct{ID int64;DeviceID int64}
func(Port)TableName()string{return "ports"}
var ormPathDevice_Ports int
`)
	if err := os.WriteFile(filepath.Join(dir, "model.go"), source, 0600); err != nil {
		t.Fatal(err)
	}
	if err := schemaCommand("sync", []string{"-dir", dir}); err == nil || !strings.Contains(err.Error(), "ormPathDevice_Ports") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "queries_gen.go")); !os.IsNotExist(err) {
		t.Fatal("generated despite conflict", err)
	}
}

// TestNativePathNames distinguishes names that already contain the separator.
func TestNativePathNames(t *testing.T) {
	a := nativePathName(model{Name: "Team_User"}, queryLink{Collection: "Roles"})
	b := nativePathName(model{Name: "Team"}, queryLink{Collection: "User_Roles"})
	if a == b {
		t.Fatal(a)
	}
}

// TestIgnoredFieldConflicts prevents sync from emitting a second declaration for unmapped fields.
func TestIgnoredFieldConflicts(t *testing.T) {
	dir := t.TempDir()
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec("CREATE TABLE devices(id INTEGER PRIMARY KEY); CREATE TABLE ports(id INTEGER PRIMARY KEY,device_id INTEGER NOT NULL REFERENCES devices(id))"); err != nil {
		t.Fatal(err)
	}
	db := &catalog{dialect: "sqlite", query: pool.Query}
	path := filepath.Join(dir, "model.go")
	for _, tc := range []struct{ member, child, want string }{
		{"ports []port", "port", "Device.ports"},
		{"Ports string `db:\"-\"`", "Port", "Device.Ports"},
		{"Ports map[string]string `db:\"-\"`", "Port", "Device.Ports"},
		{"Query string `db:\"display\"` //orm:column -", "Port", "Device.Query"},
	} {
		src := fmt.Sprintf(`package models
type Device struct {
    ID int64
    %s
}
func (Device) TableName() string { return "devices" }
type %[2]s struct { ID int64; DeviceID int64 }
func (%[2]s) TableName() string { return "ports" }
`, tc.member, tc.child)
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		if err := runSync(db, dir, false, syncOutput{native: true}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.member, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != src {
			t.Fatal("changed the model before rejecting the conflict", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "queries_gen.go")); !os.IsNotExist(err) {
			t.Fatal("generated despite conflict", err)
		}
	}
}

// TestNullableDestinations keeps NULL advice separate from the patch and leaves custom scanners alone.
func TestNullableDestinations(t *testing.T) {
	dir := t.TempDir()
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(`CREATE TABLE devices(
        id INTEGER PRIMARY KEY, label TEXT, attempts INT DEFAULT 0, opened TIMESTAMP, active BOOL,
        owner TEXT, payload BLOB, code TEXT, ready BOOL NOT NULL, note TEXT
    )`); err != nil {
		t.Fatal(err)
	}
	src := `package models
import "time"
import "database/sql"
type Device struct {
 ID int64
 Label string
 Attempts int
 Opened time.Time
 Active bool
 Owner *string
 Payload []byte
 Code Code
 Ready bool
 Note sql.NullString "db:\"note\""
}
type Code string
func(Device)TableName()string{return "devices"}
`
	if err := os.WriteFile(filepath.Join(dir, "device.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	db := &catalog{dialect: "sqlite", query: pool.Query}
	var warnings, patch bytes.Buffer
	if err := runSync(db, dir, true, syncOutput{native: true, warnings: &warnings, patch: &patch}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Device.Label: devices.label allows NULL, which cannot scan into string. Use *string or a sql.Scanner", "Device.Attempts:", "Device.Opened:", "Device.Active:"} {
		if !strings.Contains(warnings.String(), text) {
			t.Error(warnings.String())
		}
	}
	if strings.Count(warnings.String(), "allows NULL") != 4 || strings.Contains(patch.String(), "allows NULL") || patch.Len() == 0 {
		t.Fatal(warnings.String(), patch.String())
	}
	warnings.Reset()
	if err := runSync(db, dir, false, syncOutput{store: true, warnings: &warnings}); err != nil || warnings.Len() != 0 {
		t.Fatal(err, warnings.String())
	}
}
