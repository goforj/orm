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
		{"r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, \"monitor\", m.Notes, Check{}.Monitor)", "inverse must be an exported field on Note"},
		{"r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, \"monitor\", m.Notes, Note{}.hidden)", "inverse must be an exported field on Note"},
		{"r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, \"monitor\", m.Notes, \"Monitor\")", "inverse must be an exported field on Note"},
		{"r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, \"monitor\", m.Notes, Note{}.Monitor, 42)", "optional child inverse field"},
		{"r.ManyToMany(User{})", "expects a target model"},
		{"r.ManyToMany(u, Follow{}.SourceID, Follow{}.TargetID)", "empty target model literal"},
		{"r.ManyToMany(ext.User{}, Follow{}.SourceID, Follow{}.TargetID)", "in this package"},
		{"r.ManyToMany(User{}, 42, Follow{}.TargetID)", "use a child field"},
		{"r.ManyToMany(User{}, Follow{}.SourceID, Edge{}.TargetID)", "distinct fields"},
		{"r.ManyToMany(User{}, Follow{}.SourceID, Follow{}.SourceID)", "distinct fields"},
		{"r.Unknown()", "unsupported relationship"},
		{"r.BelongsTo(User{})", "expects a target model"},
		{"r.BelongsTo(u,m.OwnerID)", "empty target"},
		{"r.BelongsTo(User{},other.ID)", "key on the model receiver"},
		{"r.BelongsTo(User{},m.hidden)", "key on the model receiver"},
		{"r.BelongsTo(User{},m.OwnerID,other.User)", "model receiver"},
		{"r.BelongsTo(User{},m.OwnerID)", "requires orm.Relations"},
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
			file, err := parser.ParseFile(fset, "monitor.go", "package uptime\nimport model \""+compatImport+"\"\nfunc (m Monitor) Relationships(r model.Relationships){"+tc.body+"}", 0)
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

// TestJoinDiagnostics verifies the join against mapped fields and any declared database constraint.
func TestJoinDiagnostics(t *testing.T) {
	for _, tc := range []struct{ pivot, from, to, name, target, want string }{
		{"Missing", "Left", "Right", "Peers", "", "unmapped join model"},
		{"Edge", "Missing", "Right", "Peers", "", "Edge.Missing must be a mapped"},
		{"Edge", "Left", "Optional", "Peers", "", "Edge.Optional must be a mapped"},
		{"Edge", "Left", "Right", "Peers", "others", "conflicts with target"},
		{"Edge", "Left", "Right", "Name", "", "ambiguous User.Name"},
		{"Edge", "Left", "Right", "Peers", "users", ""},
	} {
		user := &model{Name: "User", SQL: "users", Key: "int64", KeySQL: "id", Fields: []field{{Name: "Name", Kind: "scalar", Type: "string"}}}
		edge := &model{Name: "Edge", SQL: "edges", Fields: []field{{Name: "Left", SQL: "left_id", Kind: "scalar", Type: "int64"}, {Name: "Right", SQL: "right_id", Kind: "scalar", Type: "int64"}, {Name: "Optional", SQL: "optional", Kind: "scalar", Type: "*int64"}}}
		var constraints []foreignKey
		if tc.target != "" {
			constraints = []foreignKey{{Column: "right_id", Target: tc.target, TargetColumn: "id"}}
		}
		err := addJoinPath(modelDeclaration{parent: "User", child: "User", pivot: tc.pivot, sourceKey: tc.from, targetKey: tc.to, name: tc.name}, map[string]*model{"User": user, "Edge": edge}, constraints)
		if tc.want == "" {
			if err != nil || len(user.QueryLinks) != 1 {
				t.Fatal(tc, err, user.QueryLinks)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc, err)
		}
	}
}

// TestPivotMethodCollision preserves an application's existing field or method during sync.
func TestPivotMethodCollision(t *testing.T) {
	for _, m := range []model{
		{Name: "User", reserved: map[string]bool{"EditPeers": true}},
		{Name: "User", Fields: []field{{Name: "EditPeers", Kind: "scalar"}}},
	} {
		m.QueryLinks = []queryLink{{Collection: "Peers", Pivot: "Edge"}}
		if _, err := renderQueries("app", []model{m}); err == nil || !strings.Contains(err.Error(), "User.EditPeers") {
			t.Fatal(err)
		}
	}
}

// TestRelationshipImports checks that an unrelated runtime import cannot change the selected backend.
func TestRelationshipImports(t *testing.T) {
	for _, tc := range []struct {
		imports, parameter string
		native             bool
	}{
		{`legacy "goforj.dev/orm/gorm";"goforj.dev/orm"`, "legacy.Relationships", false},
		{`core "goforj.dev/orm";"goforj.dev/orm/gorm"`, "core.Relationships", true},
		{`. "goforj.dev/orm"`, "Relationships", true},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "monitor.go", "package uptime\nimport ("+tc.imports+")\nfunc (Monitor) Relationships(r "+tc.parameter+"){r.HasMany(Check{}.MonitorID)}", 0)
		if err != nil {
			t.Fatal(err)
		}
		decls, err := modelDeclarations(fset, file)
		if err != nil || len(decls) != 1 || decls[0].native != tc.native {
			t.Fatal(decls, err)
		}
	}
}
