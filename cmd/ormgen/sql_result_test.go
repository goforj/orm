package main

import "testing"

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
