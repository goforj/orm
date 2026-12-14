package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"strings"
	"testing"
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
