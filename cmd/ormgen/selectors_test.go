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
func TestCases(t *testing.T) { _ = TestCase{}.Columns().ID; _ = Items.ID }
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
