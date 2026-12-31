package main

import (
	"go/parser"
	"go/token"
	"testing"
)

// TestSQLIdentifier covers both quoting rules shared by schema discovery and diagnostics.
func TestSQLIdentifier(t *testing.T) {
	for _, tc := range []struct{ dialect, name, want string }{
		{"sqlite", "from", `"from"`},
		{"postgres", `Mixed."Case`, `"Mixed.""Case"`},
		{"mysql", "A`B", "`A``B`"},
	} {
		if got := sqlIdentifier(tc.dialect, tc.name); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.dialect, got, tc.want)
		}
	}
}

// TestStoredProjectionNullability covers named, imported and composite codec destinations.
func TestStoredProjectionNullability(t *testing.T) {
	const src = `package models
import data "encoding/json"
import other "example.com/other"
import "time"
type Payload struct { N int }
type List[T any] []T
type Tags = List[string]
type Code string
type Document struct {
	ID int64
	Name string
	Alias Code
	Link *string
	Data []byte
	Parts [2]string
	Indexes map[string]bool
	Values any
	Meta interface{}
	Tags Tags
	Profile Payload
	Raw data.RawMessage
	Custom other.RawMessage
	CreatedAt time.Time
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "models.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]bool{
		"Name": true, "Alias": true, "Link": false, "Data": false, "Parts": true,
		"Indexes": false, "Values": false, "Meta": false, "Tags": false,
		"Profile": true, "Raw": false, "Custom": false, "CreatedAt": true,
	}
	var rules []storageRule
	for name := range expected {
		rules = append(rules, storageRule{model: "Document", field: name, serializer: "JSON"})
	}
	models, err := inspectCatalog(fset, file, optionList{"Document=documents"}, nil, nil, true, rules...)
	if err != nil || len(models) != 1 {
		t.Fatal(models, err)
	}
	for name, want := range expected {
		if f, ok := models[0].fieldNamed(name); !ok || f.storageNeedsPointer != want {
			t.Errorf("%s: got %+v, want pointer %t", name, f, want)
		}
	}
}

// TestMatchModel distinguishes complete records from projections with a similar shape.
func TestMatchModel(t *testing.T) {
	id := field{Name: "ID", SQL: "id", Kind: "scalar"}
	tenant := field{Name: "TenantID", SQL: "tenant_id", Kind: "scalar"}
	name := field{Name: "Name", SQL: "name", Kind: "scalar"}
	account := model{Name: "Account", SQL: "accounts", Fields: []field{tenant, id, name}}
	column := func(f field) sqlColumn {
		c := sqlColumn{Name: f.SQL, Original: f.SQL, NotNull: true}
		c.Table.Name = account.SQL
		return c
	}
	a, b, c := column(id), column(tenant), column(name)
	alias, foreign, missingKey, nullName := c, c, a, c
	alias.Name = "label"
	foreign.Table.Name = "profiles"
	missingKey.NotNull = false
	nullName.NotNull = false
	for _, tc := range []struct {
		name           string
		columns        []sqlColumn
		full, optional bool
		reordered      bool
	}{
		{"key first", []sqlColumn{a, b, c}, true, false, false},
		{"key second", []sqlColumn{b, a, c}, true, false, true},
		{"key last", []sqlColumn{b, c, a}, true, false, true},
		{"key first with swap", []sqlColumn{a, c, b}, true, false, true},
		{"optional reordered", []sqlColumn{b, missingKey, c}, true, true, true},
		{"nullable field", []sqlColumn{a, b, nullName}, true, false, false},
		{"duplicate", []sqlColumn{a, a, c}, false, false, false},
		{"alias", []sqlColumn{a, b, alias}, false, false, false},
		{"other table", []sqlColumn{a, b, foreign}, false, false, false},
		{"partial", []sqlColumn{a, b}, false, false, false},
		{"empty", nil, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout, ok := (sqlStatement{Columns: tc.columns}).matchModel(account)
			if ok != tc.full || layout.optional != tc.optional || layout.reordered != tc.reordered {
				t.Fatalf("got %+v, full %t", layout, ok)
			}
		})
	}
	// ID is an ordinary field when a model has an explicit composite key.
	account.KeyParts = []field{tenant, name}
	for _, tc := range []struct {
		cols     []sqlColumn
		optional bool
	}{
		{[]sqlColumn{b, missingKey, c}, false},
		{[]sqlColumn{b, a, nullName}, true},
	} {
		layout, ok := (sqlStatement{Columns: tc.cols}).matchModel(account)
		if !ok || layout.optional != tc.optional {
			t.Fatalf("wrong composite key nullability for %v", tc.cols)
		}
	}
}
