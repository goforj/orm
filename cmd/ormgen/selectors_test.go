package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite/gorm"
	"gorm.io/gorm"
)

// TestSelectorNames guards existing applications when a plural is already meaningful.
func TestSelectorNames(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "models.go", `package models
import Widgets "example.com/widgets"
type Sheep struct{}
type ormProjectTable struct{}
func Tasks(){}
var Members int
const Owners = 1
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	var models []model
	for _, name := range strings.Fields("Person Category Sheep Project Task Member Owner Widget Device Mouse Mice") {
		models = append(models, model{Name: name, TypedColumns: true})
	}
	models = append(models, model{Name: "Plain"}, model{Name: "Composite", Key: "Devices", KeyParts: []field{{Name: "ID"}}})
	var warnings bytes.Buffer
	assignSelectors(file, models, map[string]bool{}, &warnings)
	for _, m := range models {
		want := map[string]string{"Category": "Categories", "Person": "People"}[m.Name]
		if m.Selectors != want {
			t.Errorf("%s: got %q, want %q", m.Name, m.Selectors, want)
		}
		if want == "" && m.TypedColumns && !strings.Contains(warnings.String(), m.Name+"{}.Columns()") {
			t.Errorf("missing fallback for %s: %s", m.Name, warnings.String())
		}
	}
}

// TestSelectorNamesInTests keeps test helpers out of model discovery while reserving their package names.
func TestSelectorNamesInTests(t *testing.T) {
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
	if err := db.Exec("CREATE TABLE cases(id INTEGER PRIMARY KEY); CREATE TABLE items(id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"rows.go": `package rows
//orm:columns
type TestCase struct { ID int64 }
func (TestCase) TableName() string { return "cases" }
//orm:columns
type Item struct { ID int64 }
func (Item) TableName() string { return "items" }
`,
		"rows_test.go": `package rows
import "testing"
type TestHelper struct{}
func (TestHelper) TableName() string { return "not_a_real_table" }
func TestCases(t *testing.T) { _ = TestCase{}.Columns().ID; _ = Items().ID }
`,
		"external_test.go": "package rows_test\nvar Items int\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var warnings bytes.Buffer
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, warnings: &warnings}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warnings.String(), "TestCase{}.Columns()") || strings.Contains(warnings.String(), "Item{}.Columns()") {
		t.Fatalf("expected only the same-package collision, got %q", warnings.String())
	}
	runGeneratedApp(t, dir, "sqlite")
}

// TestBuildConstraints protects inactive declarations while allowing genuinely stale bindings to go away.
func TestBuildConstraints(t *testing.T) {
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
	if err := db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	write := func(name, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const tag = "//go:build ormgen_inactive\n\n"
	const model = "package rows\n//orm:columns\ntype Item struct { ID int64 }\n"
	const method = "func (Item) TableName() string { return \"items\" }\n"
	write("item.go", model+method)
	write("extra.go", tag+"package rows\nvar Items int\n")
	var warnings bytes.Buffer
	sync := func() error {
		return runSync(testCatalogDB(db), dir, false, syncOutput{native: true, warnings: &warnings})
	}
	if err := sync(); err != nil || !strings.Contains(warnings.String(), "Item{}.Columns()") {
		t.Fatal(err, warnings.String())
	}
	path := filepath.Join(dir, "queries_gen.go")
	before, err := os.ReadFile(path)
	if err != nil || bytes.Contains(before, []byte("var Items ")) {
		t.Fatal(err, string(before))
	}
	write("extra.go", tag+model+method+"var Items int\n")
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ active, inactive, want string }{
		{"", model + method, "build constraints"},
		{model, "package rows\n" + method, "build constraints"},
		{"package rows\n" + method, model, "build constraints"},
		{"//go:build linux &&\n\n" + model + method, "package rows\n", "go:build"},
	} {
		if tc.active != "" {
			write("item.go", tc.active)
		} else {
			if err := os.Remove(filepath.Join(dir, "item.go")); err != nil {
				t.Fatal(err)
			}
		}
		write("extra.go", tag+tc.inactive)
		if err := sync(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("wanted %s, got %v", tc.want, err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, before) {
			t.Fatal("sync changed inactive bindings", err)
		}
	}
	write("item.go", "package rows\n")
	write("extra.go", tag+"package rows\ntype Item struct{ Note string }\n")
	write("mkdata.go", "//go:build ignore\n\npackage main\ntype Item struct{ Note string }\n"+method)
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stale bindings retained", err)
	}
}
