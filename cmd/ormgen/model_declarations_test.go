package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestDeclarationSyntax checks direct static declarations and source-located errors before sync writes files.
func TestDeclarationSyntax(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"r.HasMany(Check{}.MonitorID)", ""},
		{"r.HasMany(Check{}.MonitorID, m.Checks)", ""},
		{"r.HasMany(Check{}.MonitorID, other.Checks)", "model receiver"},
		{"r.MorphMany(Note{}.OwnerID, Check{}.OwnerKind, \"monitor\")", "kind field on Note"},
		{"r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, \"\")", "nonempty stored kind"},
		{"return", "use direct"},
		{"r.HasMany", "expected a relationship call"},
		{"f()", "expected a relationship method"},
		{"other.HasMany(Check{}.MonitorID)", "expected r.HasOne"},
		{"r.HasOne()", "expects a child key"},
		{"r.HasOne(42)", "use a child field"},
		{"r.HasOne(check.MonitorID)", "empty model literal"},
		{"r.HasOne(Check{}.id)", "exported field"},
		{"r.HasOne(Check{}.MonitorID, name)", "string literal"},
		{"r.HasMany(Check{}.MonitorID, \"bad name\")", "invalid navigation name"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "monitor.go", "package uptime\nimport model \""+ormImport+"\"\nfunc (m Monitor) Relationships(r model.Relationships){"+tc.body+"}", 0)
			if err != nil {
				t.Fatal(err)
			}
			ds, err := modelDeclarations(fset, file)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), "monitor.go:3:") || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(ds, err)
				}
				return
			}
			if err != nil || len(ds) != 1 || ds[0].name != "Checks" || ds[0].key != "MonitorID" || ds[0].inverseName() != "Monitor" {
				t.Fatal(ds, err)
			}
		})
	}
}
