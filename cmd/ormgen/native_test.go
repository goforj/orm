package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite/gorm"
	"gorm.io/gorm"
)

// TestNativeDiscovery verifies declarations choose the native target and never overwrite app code.
func TestNativeDiscovery(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec("CREATE TABLE teams(id INTEGER PRIMARY KEY); CREATE TABLE users(id INTEGER PRIMARY KEY, team_id INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "team.go")
	src := []byte(`package domain
import "goforj.dev/orm"
type Team struct {
 ID int64
}
func (Team) TableName() string {return "teams"}
func (Team) Relationships(r orm.Relationships) {r.HasMany(User{}.TeamID)}
type User struct {
 ID int64
 TeamID int64
}
func (User) TableName() string {return "users"}
`)
	for _, old := range []string{"github.com/goforj/orm", "github.com/goforj/orm/gorm", "github.com/goforj/orm/native"} {
		previous := bytes.ReplaceAll(src, []byte(ormImport), []byte(old))
		if err := os.WriteFile(path, previous, 0600); err != nil {
			t.Fatal(err)
		}
		if err := syncModels(db, dir); err == nil || !strings.Contains(err.Error(), old) || !strings.Contains(err.Error(), ormImport) {
			t.Fatalf("expected migration guidance for %s, got %v", old, err)
		}
	}
	preview := bytes.ReplaceAll(src, []byte(ormImport), []byte(ormImport+"/native"))
	preview = bytes.ReplaceAll(preview, []byte("orm.Relationships"), []byte("native.Relationships"))
	if err := os.WriteFile(path, preview, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncModels(db, dir); err == nil || !strings.Contains(err.Error(), ormImport+"/native") {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncModels(db, dir); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(dir, "queries_gen.go")
	before, err := os.ReadFile(generated)
	if err != nil || !bytes.Contains(before, []byte("orm.Bound[Team")) || bytes.Contains(before, []byte("gorm.io/")) {
		t.Fatal(err, string(before))
	}
	for _, want := range []string{"orm.Related(\n", "// WithUsers describes the Team.Users path", "// WithUsers includes Team.Users"} {
		if !bytes.Contains(before, []byte(want)) {
			t.Errorf("missing %q in generated relationship", want)
		}
	}
	// A pre-split GORM file references the same root import as today's SQL runtime.
	legacy := []byte(syncHeader + "package domain\nimport (\n\"github.com/goforj/orm\"\n\"gorm.io/gorm\"\n)\n")
	if err := os.WriteFile(generated, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{}); err == nil || !strings.Contains(err.Error(), compatImport) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(generated); err != nil || !bytes.Equal(data, legacy) {
		t.Fatal("changed legacy bindings", err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte("InsertColumns:")) || bytes.Contains(before, []byte("func(k int64)")) {
		t.Fatal("redundant bindings for generated scalar keys", string(before))
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{check: true}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ decl, conflict string }{
		{"func (Team) Query() {}", "Team.Query"},
		{"type UserEditUpdate struct{TeamID int64}; func (*UserEditUpdate) Assignments() {}", "Assignments"},
		{"type UserEditUpdate struct{Assignments int64}", "Assignments"},
		{"type Assignments struct{TeamID int64};type UserEditUpdate struct{*Assignments}", "Assignments"},
	} {
		custom := append(bytes.Clone(src), []byte(tc.decl+"\n")...)
		if err := os.WriteFile(path, custom, 0600); err != nil {
			t.Fatal(err)
		}
		if err := syncModels(db, dir); err == nil || !strings.Contains(err.Error(), tc.conflict) {
			t.Fatal(tc.decl, err)
		}
		for file, want := range map[string][]byte{generated: before, path: custom} {
			if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
				t.Fatal(file, err)
			}
		}
	}
}

// TestSyncBackendSelection covers a mixed application where only new packages should use native queries.
func TestSyncBackendSelection(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.db")
	t.Setenv("ORM_DATABASE", path)
	db, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, flag := range []string{"-native", "-model-queries"} {
		if err := schemaCommand("sync", []string{"-store", flag}); err == nil || !strings.Contains(err.Error(), "-store cannot") {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ table, flag, file, marker string }{
		{"events", "", "queries_gen.go", ormImport},
		{"orders", "-model-queries", "queries_gen.go", gormImport},
		{"items", "-store", "store_gen.go", compatImport},
		{"devices", "", "store_gen.go", compatImport},
	} {
		dir := filepath.Join(root, tc.table)
		if _, err := db.Exec("CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY,title VARCHAR(50), code TEXT GENERATED ALWAYS AS (lower(title)) STORED)"); err != nil {
			t.Fatal(err)
		}
		if err := schemaCommand("make:model", []string{"-dir", dir, "-table", tc.table}); err != nil {
			t.Fatal(err)
		}
		if tc.table == "events" {
			path := filepath.Join(dir, "queries_gen.go")
			if err := os.WriteFile(path, []byte("package events\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := schemaCommand("sync", []string{"-dir", dir}); err == nil || !strings.Contains(err.Error(), "does not own") {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if tc.table == "devices" {
			if err := os.WriteFile(filepath.Join(dir, "hooks.go"), []byte("package devices\nimport \"gorm.io/gorm\"\nfunc (Device) AfterFind(*gorm.DB)error{return nil}\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		args := []string{"-dir", dir}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		if err := schemaCommand("sync", args); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, tc.file)
		data, err := os.ReadFile(target)
		if err != nil || !bytes.Contains(data, []byte(tc.marker)) {
			t.Fatalf("%s: %v %.200s", tc.table, err, data)
		}
		if tc.table == "orders" {
			old := bytes.ReplaceAll(data, []byte(compatImport), []byte(ormImport))
			if err := os.WriteFile(target, old, 0600); err != nil {
				t.Fatal(err)
			}
			if err := schemaCommand("sync", []string{"-dir", dir}); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, data) {
				t.Fatal("GORM bindings changed backend", err)
			}
		}
	}
	if err := schemaCommand("sync", []string{"-dir", root, "-check"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "items")
	if err := schemaCommand("sync", []string{"-dir", dir, "-native"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "store_gen.go")); !os.IsNotExist(err) {
		t.Fatal("stale store", err)
	}
	if err := schemaCommand("sync", []string{"-dir", root, "-check"}); err != nil {
		t.Fatal(err)
	}
}

// TestSQLiteRowID checks that only an actual rowid alias can receive last_insert_rowid().
func TestSQLiteRowID(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cat := &catalog{dialect: "sqlite", query: pool.Query}
	for _, tc := range []struct {
		table, ddl string
		assigned   bool
	}{
		{"normal", "(id INTEGER PRIMARY KEY)", false},
		{"explicit", "(id INTEGER PRIMARY KEY DEFAULT 12) WITHOUT ROWID", true},
		{"descending", "(id INTEGER PRIMARY KEY DESC)", true},
		{"manual", "(id INT PRIMARY KEY)", true},
	} {
		if _, err := pool.Exec("CREATE TABLE " + tc.table + tc.ddl); err != nil {
			t.Fatal(err)
		}
		m := model{Name: "Item", SQL: tc.table, KeySQL: "id", Fields: []field{{Name: "ID", Kind: "scalar", SQL: "id"}}}
		if err := mapColumnBehavior(cat, &m, nil); err != nil || m.AssignedID != tc.assigned {
			t.Errorf("%s assigned=%v: %v", tc.table, m.AssignedID, err)
		}
	}
}

// TestNativeLayout keeps wide schema lists readable in generated diffs.
func TestNativeLayout(t *testing.T) {
	fields := []field{{Name: "ID", SQL: "id", Kind: "scalar", Type: "int64"}}
	for _, name := range []string{"LastAttemptedBackup", "LastSuccessfulBackup", "LastBackupErrorMessage", "LastBackupStatusCode"} {
		fields = append(fields, field{Name: name, SQL: strings.ToLower(name), Kind: "scalar", Type: "string"})
	}
	src, err := renderNative("inventory", []model{{Name: "Device", SQL: "devices", Key: "int64", Fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if len(line) > 120 {
			t.Errorf("unwrapped line: %s", line)
		}
	}
	if !bytes.Contains(src, []byte("return &m.ID")) {
		t.Fatalf("unexpected identity binding: %s", src)
	}
}

// TestColumnBinding restricts text and numeric methods to known underlying types.
func TestColumnBinding(t *testing.T) {
	m := model{keyBases: map[string]string{"State": "string", "Alias": "State", "Counter": "uint32"}}
	for _, test := range []struct{ input, kind, value string }{
		{"string", "TextColumn", "string"},
		{"Alias", "TextColumn", "Alias"},
		{"*State", "NullableTextColumn", "State"},
		{"*int64", "NullableNumberColumn", "int64"},
		{"Counter", "NumberColumn", "Counter"},
		{"*Counter", "NullableNumberColumn", "Counter"},
		{"float64", "FloatColumn", "float64"},
		{"*float32", "NullableFloatColumn", "float32"},
		{"sql.NullString", "Column", "sql.NullString"},
		{"bool", "Column", "bool"},
	} {
		kind, value := m.columnBinding(field{Type: test.input})
		if kind != test.kind || value != test.value {
			t.Errorf("%s bound as %s[%s], want %s[%s]", test.input, kind, value, test.kind, test.value)
		}
	}
}

// TestRequiredPointerColumns checks the selector against the schema while preserving the model.
func TestRequiredPointerColumns(t *testing.T) {
	m := model{keyBases: map[string]string{"Code": "string", "Label": "string", "Count": "int64", "Rate": "float32"}}
	for _, tc := range []struct{ typ, kind, value string }{
		{"*string", "TextColumn", "string"},
		{"*int64", "NumberColumn", "int64"},
		{"*float64", "FloatColumn", "float64"},
		{"*bool", "Column", "bool"},
		{"*time.Time", "Column", "time.Time"},
		{"*Label", "TextColumn", "Label"},
		{"*Count", "NumberColumn", "Count"},
		{"*Rate", "FloatColumn", "Rate"},
		{"*Code", "PointerColumn", "Code"},
		{"*custom.ID", "PointerColumn", "custom.ID"},
	} {
		kind, value := m.columnBinding(field{Type: tc.typ, NotNull: true, PointerEncoder: tc.typ == "*Code"})
		if kind != tc.kind || value != tc.value {
			t.Errorf("%s bound as %s[%s], want %s[%s]", tc.typ, kind, value, tc.kind, tc.value)
		}
	}
}

// TestEncodedNumberColumns keeps arithmetic off fields whose stored units can differ.
func TestEncodedNumberColumns(t *testing.T) {
	m := model{keyBases: map[string]string{"Units": "int64", "Rate": "float32"}}
	for _, typ := range []string{"Units", "Rate"} {
		for _, f := range []field{{Type: "*" + typ, PointerEncoder: true}, {Type: "*" + typ, ValueEncoder: true}} {
			if kind, value := m.columnBinding(f); kind != "NullableColumn" || value != typ {
				t.Fatal(kind, value)
			}
		}
		if kind, value := m.columnBinding(field{Type: typ, ValueEncoder: true}); kind != "Column" || value != typ {
			t.Fatal(kind, value)
		}
	}
}
