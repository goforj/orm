package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestInspect rejects inputs the POC cannot map without guessing.
func TestInspect(t *testing.T) {
	const src = "package fixture; type A struct { ID int64; ParentID int64 }; type B struct { ID int64; Data []int }; type C struct { Name string }"
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "models.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ models, cols optionList }{
		{optionList{"A"}, nil}, {optionList{"A=a", "A=b"}, nil}, {optionList{"A=a;drop"}, nil}, {optionList{"Z=z"}, nil},
		{optionList{"C=c"}, nil}, {optionList{"B=b"}, nil}, {optionList{"A=a"}, optionList{"A.Typo=value"}},
	} {
		if _, err := inspect(fset, file, c.models, c.cols); err == nil {
			t.Fatal(c)
		}
	}
	models, err := inspect(fset, file, optionList{"A=rows"}, optionList{"A.ParentID=parent_ref"})
	if err != nil || models[0].Fields[1].SQL != "parent_ref" {
		t.Fatal(models, err)
	}
}

// TestTableMethods binds handwritten table methods to the store that created the table.
func TestTableMethods(t *testing.T) {
	const src = `package fixture
type A struct{ ID int64 }
type B struct{ ID int64 }
type C struct{ ID int64 }
func (*ATable) Checks() {}
func (BTable) Checks() {}
func (C) Checks() {}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "models.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	models, err := inspect(fset, file, optionList{"A=aa", "B=bb", "C=cc"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !models[0].HasTableMethods || !models[1].HasTableMethods || models[2].HasTableMethods {
		t.Fatal(models)
	}
}

// TestHasManyDiagnostics locates bad declarations before generating Go code.
func TestHasManyDiagnostics(t *testing.T) {
	const header = `package sample
type ParentID int64
type ChildID int64
type Parent struct { ID ParentID; Children []Child }
type Child struct { ID ChildID; ParentID ParentID; Parent *Parent }
func (Parent) Relationships(s *Store) {
`
	for _, tc := range []struct{ call, message string }{
		{"s.HasMany(s.Parents.Children,s.Childs.ID,s.Childs.Parent)", "has type ChildID"},
		{"s.HasMany(s.Parents.ID,s.Childs.ParentID,s.Childs.Parent)", "must be a many relationship"},
		{"s.HasMany(s.Parents.Children,s.Childs.ParentID,s.Childs.ParentID)", "must be a one relationship"},
		{"s.HasMany(s.Parents.Children,0,s.Childs.Parent)", "argument 2 must be a field"},
		{"s.HasMany(s.Parents.Children,s.Childs.ParentID)", "expects a collection"},
		{"if true {s.HasMany(s.Parents.Children,s.Childs.ParentID,s.Childs.Parent)}", "use a direct s.HasMany call"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "models.go", header+tc.call+"\n}", 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = inspect(fset, file, optionList{"Parent=parents", "Child=children"}, nil)
			if err == nil || !strings.HasPrefix(err.Error(), "models.go:7:") || !strings.Contains(err.Error(), tc.message) {
				t.Fatal(err)
			}
		})
	}
}

// TestModelQueryConflicts keeps handwritten behavior from being shadowed by query methods.
func TestModelQueryConflicts(t *testing.T) {
	for _, tc := range []struct {
		model model
		want  string
	}{
		{model{HasTableMethods: true}, "store-based hooks"},
		{model{Fields: []field{{Name: "Checks", Kind: "many"}}}, "HasMany declaration"},
		{model{HasRelationships: true}, "store-based hooks"},
		{model{reserved: map[string]bool{"Query": true}}, "Query already exists"},
		{model{Fields: []field{{Name: "Query"}}}, "Query already exists"},
		{model{Fields: []field{{Name: "WithChecks"}}, QueryLinks: []queryLink{{Collection: "Checks"}}}, "WithChecks conflicts"},
	} {
		tc.model.Name = "Monitor"
		if _, err := renderQueries("models", []model{tc.model}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q, got %v", tc.want, err)
		}
	}
}

// TestTimeFieldImports recognizes timestamp aliases while keeping unrelated package types unsupported.
func TestTimeFieldImports(t *testing.T) {
	for _, tc := range []struct {
		pkg   string
		valid bool
	}{{"time", true}, {"example.com/clock", false}} {
		fset := token.NewFileSet()
		src := "package domain\nimport clock \"" + tc.pkg + "\"\ntype Event struct { ID int64; CreatedAt clock.Time; ReviewedAt *clock.Time }"
		file, err := parser.ParseFile(fset, "event.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		models, err := inspect(fset, file, optionList{"Event=events"}, nil)
		if !tc.valid {
			if err == nil {
				t.Fatal("unrelated package accepted as time")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, render := range []func(string, []model) ([]byte, error){renderStore, renderQueries} {
			out, err := render("domain", models)
			if err != nil || !strings.Contains(string(out), "\"time\"") || !strings.Contains(string(out), "**time.Time") {
				t.Fatal(string(out), err)
			}
		}
	}
}

// TestLifecycleMarker rejects ambiguous declarations and resolves the marker's import.
func TestLifecycleMarker(t *testing.T) {
	for _, tc := range []struct{ pkg, fields, want string }{
		{"goforj.dev/orm/gorm", "Retired db.DeletedAt", ""},
		{"goforj.dev/orm/gorm", "A db.DeletedAt; B db.DeletedAt", "multiple soft deletion timestamps"},
		{"other/orm", "Retired db.DeletedAt", "unsupported"},
		{"goforj.dev/orm/gorm", "Retired *db.DeletedAt", "extra pointer"},
		{"goforj.dev/orm", "Retired *db.DeletedAt `db:\"retired\"`", "extra pointer"},
	} {
		set := token.NewFileSet()
		src := "package example\nimport db \"" + tc.pkg + "\"\ntype Item struct{ ID int64; " + tc.fields + " }"
		file, err := parser.ParseFile(set, "item.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		models, err := inspect(set, file, optionList{"Item=items"}, nil)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(tc, err)
			}
		} else if err != nil || models[0].Fields[1].Mapper != "SoftDeleteField" {
			t.Fatal(models, err)
		} else {
			update, err := parser.ParseFile(set, "update.go", "package example; import db \"goforj.dev/orm/gorm\"; type ItemRetireUpdate struct{ Retired db.DeletedAt }", 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := discoverUpdates(set, update, models, "ORMColumns"); err == nil || !strings.Contains(err.Error(), "not a writable field") {
				t.Fatal(err)
			}
		}
	}
}

// TestKeyExpr keeps the discriminator on inverse lookups and preserves nullable references.
func TestKeyExpr(t *testing.T) {
	link := queryLink{Foreign: "OwnerID", KindField: "OwnerKind", KindValue: "a\"b"}
	if got := link.KeyExpr(); got != "&c.OwnerID" {
		t.Fatal(got)
	}
	link.Nullable = true
	if got := link.KeyExpr(); got != "c.OwnerID" {
		t.Fatal(got)
	}
	link.Inverse = true
	if got := link.KeyExpr(); got != `orm.MorphKey(c.OwnerID, c.OwnerKind, "a\"b")` {
		t.Fatal(got)
	}
	link.Nullable = false
	if got := link.KeyExpr(); got != `orm.MorphKey(&c.OwnerID, c.OwnerKind, "a\"b")` {
		t.Fatal(got)
	}
	link.KindField = ""
	if got := link.KeyExpr(); got != "&c.OwnerID" {
		t.Fatal(got)
	}
}

// TestKeyDeclarations bounds alias cycles and preserves imported key aliases for the compiler.
func TestKeyDeclarations(t *testing.T) {
	for _, tc := range []struct {
		source string
		valid  bool
	}{
		{"type Key = external.ID", true},
		{"type Key = External[int64]", true},
		{"type Key = (string)", true},
		{"type Key = Other;type Other Key", false},
		{"type Key = Other;type Other = Key", false},
		{"type Key []int64", false},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "model.go", "package fixture;type Device struct { ID Key };"+tc.source, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = inspect(fset, file, optionList{"Device=devices"}, nil)
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.source, err)
		}
	}
}

// TestPointerEncoderDiscovery keeps ordinary Value methods out of database conversion.
func TestPointerEncoderDiscovery(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   bool
	}{
		{"func (*Code) Value() (d.Value, error)", true},
		{"func (*Alias) Value() (Stored, Err)", true},
		{"func (*Code) Value() (int64, bool)", false},
		{"func (*Code) Value() (d.Value, bool)", false},
		{"func (*Code) Value() (*d.Value, error)", false},
		{"func (*Code) Value() (d.Value, *Err)", false},
		{"func (*Code) Value(x int) (d.Value, error)", false},
		{"func (Code) Value() (d.Value, error)", false},
	} {
		src := `package domain
import d "database/sql/driver"
type Code int64
type Alias = Code
type Stored = d.Value
type Err = error
type Item struct { ID int64; Count *Alias }
` + tc.method
		fs := token.NewFileSet()
		file, err := parser.ParseFile(fs, "item.go", src, 0)
		if err != nil {
			t.Fatal(err)
		}
		models, err := inspectCatalog(fs, file, optionList{"Item=items"}, nil, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		count, ok := models[0].fieldNamed("Count")
		if !ok || count.PointerEncoder != tc.want || count.ValueEncoder != strings.HasPrefix(tc.method, "func (Code)") {
			t.Errorf("%s: pointer encoder=%v, want %v", tc.method, count.PointerEncoder, tc.want)
		}
	}
}
