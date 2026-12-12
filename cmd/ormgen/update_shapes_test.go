package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestUpdateShapes validates app-owned struct declarations, including nested and mismatched fields.
func TestUpdateShapes(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"type DeviceStatusUpdate struct{ Name string }", ""},
		{`import time "example.com/other"; type DeviceStatusUpdate struct{ At time.Time }`, "standard time"},
		{"type DeviceStatusUpdate struct{ Typo string }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ ID int64 }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ Legs []Leg }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ Name int }", "requires string"},
		{"type DeviceStatusUpdate struct{}", "no writable fields"},
		{"type DeviceStatusUpdate struct{ DeviceStatusUpdate }", "recursive"},
		{"type DeviceStatusUpdate struct{ Other }", "local, non-generic"},
		{"type DeviceStatusUpdate struct{ *Other }", "local, non-generic"},
		{"type DeviceStatusUpdate struct{ *ext.Other }", "embed a local struct"},
		{"type DeviceStatusUpdate struct{ *DeviceStatusUpdate }", "recursive"},
		{"type Empty struct{};type DeviceStatusUpdate struct{ *Empty }", "no writable fields"},
		{"type Base struct{ ID int64 };type DeviceStatusUpdate struct{ *Base }", "not a writable field"},
		{"type Base struct{ Name string };type DeviceStatusUpdate struct{ *Base; Name string }", "ambiguous"},
		{"type ORMColumns struct{ Name string };type DeviceStatusUpdate struct{ *ORMColumns }", "conflicts with generated method"},
		{"type DeviceStatusUpdate[T any] struct{ Name T }", "non-generic"},
		{"type DeviceStatusUpdate = struct{ Name string }", "struct definition"},
		{"type Base struct{ Name string }; type DeviceStatusUpdate struct{ Base; Name string }", "ambiguous"},
		{"type DeviceStatusUpdate struct{ Name string }; func (*DeviceStatusUpdate) ORMColumns(){}", "already exists"},
		{"type DeviceStatusUpdate struct{ ORMColumns string }", "conflicts with generated method"},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "models.go", "package devices\n"+tc.body, 0)
		if err != nil {
			t.Fatal(err)
		}
		models := []model{{Name: "Device", KeySQL: "id", Fields: []field{
			{Name: "ID", Kind: "scalar", Type: "int64", SQL: "id"},
			{Name: "Name", Kind: "scalar", Type: "string", SQL: "display_name"},
			{Name: "Legs", Kind: "many"},
		}}}
		err = discoverUpdates(fset, file, models, "ORMColumns")
		if tc.want == "" {
			if err != nil || len(models[0].Updates) != 1 || models[0].Updates[0].Fields[0].SQL != "display_name" {
				t.Fatal(tc.body, models, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.body, tc.want, err)
		}
	}
}

// TestUpdateWriterName leaves existing package declarations intact on regeneration.
func TestUpdateWriterName(t *testing.T) {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "model.go", `package things
var ormColumnsThingEditUpdate = 1
const ormColumnsThingEditUpdate_ = 2
type ThingEditUpdate struct{ Count int }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	models := []model{{Name: "Thing", KeySQL: "id", Fields: []field{{Name: "Count", Kind: "scalar", SQL: "count", Type: "int"}}}}
	if err := discoverUpdates(set, file, models, "ORMColumns"); err != nil {
		t.Fatal(err)
	}
	if got := models[0].Updates[0].Writer; got != "ormColumnsThingEditUpdate__" {
		t.Fatal(got)
	}
}

// TestUpdatePermissions checks live column metadata before replacing the last valid bindings.
func TestUpdatePermissions(t *testing.T) {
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
	if err := db.Exec(`CREATE TABLE links (
		owner INTEGER NOT NULL, target TEXT NOT NULL,
		id INTEGER NOT NULL DEFAULT 5, score INTEGER NOT NULL DEFAULT 1,
		doubled INTEGER GENERATED ALWAYS AS (score * 2) STORED,
		PRIMARY KEY(owner,target)
	)`).Error; err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "link.go")
	const model = `// Package links exercises a composite key with an unrelated ID field.
package links

// Link identifies each score by owner and target.
type Link struct {
	Owner int64
	Target string
	ID int64
	Score int64
	Doubled int64
}

// TableName selects the fixture table.
func (Link) TableName() string { return "links" }
`
	write := func(extra string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(model+extra), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("// LinkScoreUpdate changes both defaulted fields.\ntype LinkScoreUpdate struct{ ID, Score int64 }\n")
	if err := syncMappings(db, dir, true); err != nil {
		t.Fatal(err)
	}
	bindings := filepath.Join(dir, "queries_gen.go")
	original := read(bindings)
	if !strings.Contains(original, "orm.MapUpdateInto(t, ormColumnsLinkScoreUpdate)") || !strings.Contains(original, `orm.DefaultField(t, "id",`) {
		t.Fatal("defaulted non-key fields omitted")
	}
	for _, tc := range []struct{ name, fields string }{
		{"Owner", "Owner int64"},
		{"Target", "Target string"},
		{"Doubled", "Score int64; Doubled int64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := "// LinkEditUpdate includes a read-only field.\ntype LinkEditUpdate struct{ " + tc.fields + " }\n"
			write(extra)
			err := syncMappings(db, dir, true)
			if err == nil || !strings.Contains(err.Error(), "LinkEditUpdate: "+tc.name+" is not a writable field of Link") {
				t.Errorf("unexpected error: %v", err)
			}
			if read(path) != model+extra || read(bindings) != original {
				t.Error("failed sync changed model or bindings")
			}
		})
	}
}

// TestNestedUpdateGroups compiles mixed embeddings, including a group name that shadows a promoted column.
func TestNestedUpdateGroups(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "catalog")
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
	if err := db.Exec("CREATE TABLE devices (id INTEGER PRIMARY KEY, display_name TEXT NOT NULL, active INTEGER NOT NULL, owner_id INTEGER)").Error; err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"device.go", "device_test.go"} {
		body, err := os.ReadFile(filepath.Join("testdata", "groups", file))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), body, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := syncMappings(db, dir, true); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, true, syncOutput{check: true}); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, dir, "sqlite")
}
