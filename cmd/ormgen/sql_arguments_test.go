package main

import (
	"strings"
	"testing"
)

// TestModelBooleanArguments prevents a parameter name or display width alone
// from changing integer filters and existing context-first methods.
func TestModelBooleanArguments(t *testing.T) {
	m := model{Name: "Review", SQL: "reviews", Fields: []field{
		{SQL: "published", Kind: "scalar", Type: "bool"},
		{SQL: "approved", Kind: "scalar", Type: "*bool"},
		{SQL: "rating", Kind: "scalar", Type: "int64"},
	}}
	for _, tc := range []struct {
		name, dialect, table, column, sqlType string
		width                                 int
		read, required                        bool
		want                                  string
	}{
		{"boolean", "mysql", "reviews", "published", "tinyint", 1, true, true, "bool"},
		{"nullable", "mysql", "reviews", "approved", "tinyint", 1, true, false, "*bool"},
		{"nullable argument", "mysql", "reviews", "published", "tinyint", 1, true, false, "*bool"},
		{"numeric", "mysql", "reviews", "rating", "tinyint", 1, true, true, "int64"},
		{"other table", "mysql", "flags", "published", "tinyint", 1, true, true, "int64"},
		{"unknown column", "mysql", "reviews", "other", "tinyint", 1, true, true, "int64"},
		{"missing origin", "mysql", "reviews", "", "tinyint", 1, true, true, "int64"},
		{"width", "mysql", "reviews", "published", "tinyint", 3, true, true, "int64"},
		{"integer", "mysql", "reviews", "published", "int", 1, true, true, "int64"},
		{"eager", "mysql", "reviews", "published", "tinyint", 1, false, true, "int64"},
		{"other dialect", "sqlite", "reviews", "published", "tinyint", 1, true, true, "int64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := sqlColumn{Name: "visible", Original: tc.column, Length: tc.width, NotNull: tc.required}
			c.Type.Name, c.Table.Name = tc.sqlType, tc.table
			s := sqlStatement{Params: []sqlParam{{Number: 1, Column: c}}}
			args, err := s.arguments(&sqlMethods{}, m, tc.dialect, []model{m}, tc.read, false)
			if err != nil || strings.Join(args.params, ", ") != "visible "+tc.want {
				t.Fatalf("got %v, %v", args.params, err)
			}
			if s.Params[0].Column.Type.Name != tc.sqlType {
				t.Fatal("binding changed the sqlc metadata")
			}
		})
	}
}
