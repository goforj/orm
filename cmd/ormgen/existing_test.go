package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite/gorm"
	"gorm.io/gorm"
)

// TestExistingModels compiles migrated models and proves sync leaves handwritten source byte-for-byte intact.
func TestExistingModels(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "existing.db")
	t.Setenv("ORM_EXISTING_DB", dbPath)
	db, err := gorm.Open(sqlite.Open(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, ddl := range []string{
		"CREATE TABLE existing_owners(owner_key INTEGER PRIMARY KEY,name TEXT NOT NULL)",
		"CREATE TABLE existing_records(record_key INTEGER PRIMARY KEY,owner_ref INTEGER,record_label TEXT,code TEXT NOT NULL)",
		"CREATE TABLE existing_audits(id INTEGER PRIMARY KEY,owner_ref INTEGER NOT NULL)",
		"CREATE TABLE existing_assigned(assigned_key BIGINT PRIMARY KEY,name TEXT NOT NULL)",
		"CREATE TABLE existing_tags(id INTEGER PRIMARY KEY,name TEXT NOT NULL)",
		"CREATE TABLE existing_assignments(owner_ref INTEGER NOT NULL,tag_ref INTEGER NOT NULL,PRIMARY KEY(owner_ref,tag_ref))",
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	source, err := os.ReadFile("testdata/existing/models.go")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "models.go")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true}); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(generated, []byte("func (Owner) Columns()")) {
		t.Fatal("unrequested selectors")
	}
	if bytes.Contains(generated, []byte("EditTags(")) {
		t.Fatal("generated an unsafe narrowing membership writer")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(source, after) {
		t.Fatal("handwritten model changed", err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, check: true}); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/existing/models_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models_test.go"), fixture, 0600); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, dir, "sqlite")
}

// TestExistingScalarValidation rejects malformed mappings before generating uncompilable scalar bindings.
func TestExistingScalarValidation(t *testing.T) {
	for _, tc := range []struct{ fields, want string }{
		{"DeletedAt orm.DeletedAt `db:\"-\"`", "cannot ignore the soft deletion timestamp"},
		{"Value string `db:\"bad column\"`", "invalid db column"},
		{"Value func() `db:\"value\"`", "unsupported scalar type"},
		{"Value missing.Type `db:\"value\"`", "cannot resolve scalar type import"},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "models.go", "package existing;import \"goforj.dev/orm\";type Row struct{ID int64;"+tc.fields+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = inspect(fset, file, optionList{"Row=rows"}, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc, err)
		}
	}
}

// TestExistingKeyFailures identifies unsupported generated integer keys before changing application files.
func TestExistingKeyFailures(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, tc := range []struct {
		ddl     string
		options syncOutput
		want    string
	}{
		{"id INTEGER PRIMARY KEY", syncOutput{native: true}, "Thing.Id: generated integer identities require underlying type int64"},
		{"id BIGINT PRIMARY KEY", syncOutput{store: true}, "assigned integer keys require native queries"},
	} {
		if err := db.Exec("DROP TABLE IF EXISTS things;CREATE TABLE things(" + tc.ddl + ")").Error; err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		source := []byte("package existing;type Thing struct{Id int `db:\"id\"`};func(Thing)TableName()string{return \"things\"}")
		path := filepath.Join(dir, "thing.go")
		if err := os.WriteFile(path, source, 0600); err != nil {
			t.Fatal(err)
		}
		err := runSync(testCatalogDB(db), dir, false, tc.options)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.want, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(source, after) {
			t.Fatal("changed rejected model", err)
		}
	}
}

// TestExistingImportNames preserves ordinary versioned package names and rejects ambiguous generated scopes.
func TestExistingImportNames(t *testing.T) {
	for _, tc := range []struct{ path, want string }{{"github.com/volatiletech/null/v8", "null"}, {"example.com/p/v2", "p"}, {"example.com/vault", "vault"}} {
		if got := importName(&ast.ImportSpec{}, tc.path); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	// Only the compatibility templates always import GORM.
	models := []model{{TypedColumns: true, Fields: []field{{Imports: map[string]scalarPackage{"gorm": {path: gormImport}}}}}}
	for _, native := range []bool{true, false} {
		want := ""
		if native {
			want = `"gorm.io/gorm"`
		}
		imports, err := scalarImports(models, native)
		if err != nil || strings.Join(imports, ",") != want {
			t.Fatalf("native=%v: %v, %v", native, imports, err)
		}
	}
	for _, fields := range [][]field{
		{{Imports: map[string]scalarPackage{"value": {path: "example.com/one"}}}, {Imports: map[string]scalarPackage{"value": {path: "example.com/two"}}}},
		{{Imports: map[string]scalarPackage{"orm": {path: "example.com/other"}}}},
		{{Imports: map[string]scalarPackage{"orm": {path: ormImport}}}},
	} {
		if _, err := scalarImports([]model{{Fields: fields}}, false); err == nil {
			t.Fatal("accepted ambiguous scalar imports")
		}
	}
}

// TestExistingReferenceConversions covers nullable wrappers and rejects unknown or narrowing key layouts.
func TestExistingReferenceConversions(t *testing.T) {
	for _, tc := range []struct {
		typ, path       string
		required, valid bool
	}{
		{"sql.NullInt64", "database/sql", false, true},
		{"sql.NullString", "database/sql", false, false},
		{"sql.NullInt64", "database/sql", true, false},
		{"null.Int", "github.com/volatiletech/null/v8", false, true},
		{"null.Int", "github.com/goforj/null/v6", false, true},
		{"null.Int64", "github.com/goforj/null/v6", false, true},
		{"null.Int", "github.com/goforj/null/v6", true, false},
		{"null.String", "github.com/goforj/null/v6", false, false},
		{"null.Uint64", "github.com/goforj/null/v6", false, false},
		{"null.Int", "github.com/goforj/null/v7", false, false},
		{"null.Int", "example.com/other", false, false},
		{"int32", "", true, true},
		{"*int32", "", false, true},
		{"*int32", "", true, false},
		{"uint64", "", true, false},
	} {
		name, _, _ := strings.Cut(tc.typ, ".")
		f := field{Name: "OwnerId", Type: tc.typ, Imports: map[string]scalarPackage{name: {path: tc.path}}}
		if got := compatibleReference(&model{}, f, &model{Key: "int64"}, tc.required); got != tc.valid {
			t.Fatal(tc, got)
		}
	}
}

// TestGoForjNullableReferences preserves the wrapper's promoted values and rejects narrowing keys.
func TestGoForjNullableReferences(t *testing.T) {
	for _, tc := range []struct{ typ, value, key string }{
		{"Int", "Int64", "int64"},
		{"Int64", "Int64", "int64"},
		{"String", "String", "string"},
	} {
		f := field{Name: "OwnerID", Type: "null." + tc.typ, Imports: map[string]scalarPackage{"null": {path: "github.com/goforj/null/v6"}}}
		if !compatibleReference(&model{}, f, &model{Key: tc.key}, false) {
			t.Fatal("rejected nullable reference", tc.typ)
		}
		want := "if !c.OwnerID.Valid{return nil};k:=" + tc.key + "(c.OwnerID." + tc.value + ");return &k"
		if got := referenceBody("c", f, tc.key, true); got != want {
			t.Fatal(got, want)
		}
		if compatibleReference(&model{}, f, &model{Key: "int"}, false) {
			t.Fatal("accepted incompatible int key", tc.typ)
		}
	}
}

// TestKeylessPivot compiles set-based membership edits without assigning an identity to bridge rows.
func TestKeylessPivot(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "pivot.db")
	t.Setenv("ORM_KEYLESS_PIVOT_DB", dbPath)
	db, err := gorm.Open(sqlite.Open(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, ddl := range []string{
		"CREATE TABLE owners(id INTEGER PRIMARY KEY)",
		"CREATE TABLE tags(id INTEGER PRIMARY KEY)",
		"CREATE TABLE links(note TEXT NOT NULL,owner_id INTEGER NOT NULL,tag_id INTEGER NOT NULL)",
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	source := `package pivot
import "goforj.dev/orm"
type Owner struct { ID int64; Tags []Tag }
func (Owner) TableName() string { return "owners" }
func (m Owner) Relationships(r orm.Relations) { r.ManyToMany(Tag{}, Link{}.OwnerID, Link{}.TagID, m.Tags) }
type Tag struct { ID int64 }
func (Tag) TableName() string { return "tags" }
//orm:keyless
type Link struct { Note string; OwnerID int64; TagID int64 }
func (Link) TableName() string { return "links" }
`
	if err := os.WriteFile(filepath.Join(dir, "models.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true}); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, check: true}); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/keylesspivot/models_test.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models_test.go"), fixture, 0600); err != nil {
		t.Fatal(err)
	}
	runGeneratedApp(t, dir, "sqlite")
}

// TestMorphInverse compiles independent discriminator paths and rejects conflicting child destinations.
func TestMorphInverse(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "morph.db")
	t.Setenv("ORM_MORPH_INVERSE_DB", dbPath)
	db, err := gorm.Open(sqlite.Open(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, ddl := range []string{
		"CREATE TABLE posts(id INTEGER PRIMARY KEY)",
		"CREATE TABLE comments(id INTEGER PRIMARY KEY,owner_id INTEGER NOT NULL,owner_kind TEXT NOT NULL)",
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, inverse, fields, method, want string }{
		{"explicit", ", Comment{}.MentionedPost", "Post *Post; MentionedPost *Post", "", ""},
		{"generated field", ", Comment{}.MentionedPost", "", "", ""},
		{"ambiguous default", "", "", "", "fifth MorphMany argument"},
		{"duplicate inverse", ", Comment{}.Post", "", "", "ambiguous Comment.Post"},
		{"scalar inverse", ", Comment{}.MentionedPost", "MentionedPost string", "", "ambiguous Comment.MentionedPost"},
		{"wrong model inverse", ", Comment{}.MentionedPost", "MentionedPost *Comment", "", "ambiguous Comment.MentionedPost"},
		{"method inverse", ", Comment{}.MentionedPost", "", "func (Comment) MentionedPost() {}", "conflicts with a method"},
		{"load method", ", Comment{}.MentionedPost", "", "func (Comment) WithMentionedPost() {}", "conflicts with a generated eager-load method"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			source := `package morph
import "goforj.dev/orm"
type Post struct { ID int64; Comments []Comment; Mentions []Comment }
func (Post) TableName() string { return "posts" }
func (m Post) Relationships(r orm.Relations) {
 r.MorphMany(Comment{}.OwnerID, Comment{}.OwnerKind, "post", m.Comments)
 r.MorphMany(Comment{}.OwnerID, Comment{}.OwnerKind, "mention", m.Mentions` + tc.inverse + `)
}
type Comment struct { ID int64; OwnerID int64; OwnerKind string; ` + tc.fields + ` }
func (Comment) TableName() string { return "comments" }
` + tc.method
			path := filepath.Join(dir, "models.go")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(tc.want, err)
				}
				if after, err := os.ReadFile(path); err != nil || string(after) != source {
					t.Fatal("rewrote rejected model", err)
				}
				if _, err := os.Stat(filepath.Join(dir, "queries_gen.go")); !os.IsNotExist(err) {
					t.Fatal("wrote rejected bindings", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, check: true}); err != nil {
				t.Fatal(err)
			}
			if tc.name != "explicit" {
				return
			}
			fixture, err := os.ReadFile("testdata/morphinverse/models_test.go")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "models_test.go"), fixture, 0600); err != nil {
				t.Fatal(err)
			}
			runGeneratedApp(t, dir, "sqlite")
		})
	}
}

// TestExistingStoreKey checks the unique inverse in the compatibility backend.
func TestExistingStoreKey(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "store.db")))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, ddl := range []string{"CREATE TABLE owners(owner_key INTEGER PRIMARY KEY)", "CREATE TABLE profiles(id INTEGER PRIMARY KEY,owner_id INTEGER NOT NULL UNIQUE REFERENCES owners(owner_key))"} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	source := "package existing\ntype Owner struct{Id int64 `db:\"owner_key\"`}\nfunc (Owner) TableName() string{return \"owners\"}\ntype Profile struct{ID int64;OwnerID int64}\nfunc (Profile) TableName() string{return \"profiles\"}\n"
	if err := os.WriteFile(filepath.Join(dir, "models.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{store: true}); err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(filepath.Join(dir, "store_gen.go"))
	if err != nil || !bytes.Contains(output, []byte("orm.HasOne(s.Owners.Profile, s.Owners.Id,")) {
		t.Fatal(string(output), err)
	}
}

// TestColumnOptIn keeps selectors local to requested models and protects application declarations.
func TestColumnOptIn(t *testing.T) {
	for _, tc := range []struct {
		extra, method string
		want          bool
	}{
		{"", "", true},
		{"Columns string", "", false},
		{"", "func (Row) Columns() {}", false},
	} {
		fset := token.NewFileSet()
		src := "package rows\n//orm:columns\ntype Row struct{ID int64;" + tc.extra + "}\n" + tc.method
		file, err := parser.ParseFile(fset, "row.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		ms, err := inspect(fset, file, optionList{"Row=rows"}, nil)
		if err == nil {
			var data []byte
			data, err = renderNative("rows", ms)
			if err == nil && !bytes.Contains(data, []byte("func (Row) Columns()")) {
				t.Fatal(string(data))
			}
		}
		if (err == nil) != tc.want || err != nil && !strings.Contains(err.Error(), "Columns conflicts") {
			t.Fatal(tc, err)
		}
	}
}

// TestColumnBackend keeps native selector directives inert on compatibility bindings.
func TestColumnBackend(t *testing.T) {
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
	src := []byte("package rows\n//orm:columns\ntype Item struct{ID int64}\nfunc(Item)TableName()string{return \"items\"}\n")
	if err := os.WriteFile(filepath.Join(dir, "item.go"), src, 0600); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	if err := runSync(testCatalogDB(db), dir, false, syncOutput{store: true, warnings: &warnings}); err != nil || !strings.Contains(warnings.String(), "selectors require native") {
		t.Fatal(err, warnings.String())
	}
}

// TestScaffoldDiscovery protects existing bindings when a table method becomes dynamic.
func TestScaffoldDiscovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "devices")
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cat := testCatalogDB(db)
	for _, ddl := range []string{"CREATE TABLE devices(id INTEGER PRIMARY KEY,name TEXT,temperature REAL,delta REAL NOT NULL)", "CREATE TABLE reports(id INTEGER PRIMARY KEY,columns TEXT)"} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"devices", "reports"} {
		if err := scaffold(cat, dir, table, ""); err != nil {
			t.Fatal(err)
		}
	}
	sync := func() error { return runSync(cat, dir, false, syncOutput{}) }
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	generated := filepath.Join(dir, "queries_gen.go")
	original, err := os.ReadFile(generated)
	if err != nil || !bytes.Contains(original, []byte("func (Device) Columns()")) || bytes.Contains(original, []byte("func (Report) Columns()")) {
		t.Fatal(err, string(original))
	}
	path := filepath.Join(dir, "device.go")
	for _, body := range []string{"return table", "name := table; return name"} {
		src := "package devices\nconst table = \"devices\"\ntype Device struct{ID int64}\nfunc (*Device) TableName() string {" + body + "}\n"
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		if err := sync(); err == nil || !strings.Contains(err.Error(), "Device.TableName must return a string literal") {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(generated); err != nil || !bytes.Equal(got, original) {
			t.Fatal("lost existing bindings", err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(generated); err != nil || bytes.Contains(got, []byte("DeviceQuery")) {
		t.Fatal("stale device", err)
	}
}

// TestExplicitScalarAlias compiles a package whose declared name differs from its path basename.
func TestExplicitScalarAlias(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "types"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "types", "name.go"), []byte("package domain\n// Name identifies a row.\ntype Name string\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src := `package rows
import (
	"database/sql"
	types "example.com/app/types"
	time "time"
)
// Item uses both generated and imported time references.
//orm:columns
type Item struct {
	ID int64
	Name types.Name ` + "`db:\"name\"`" + `
	Created time.Time
	Updated sql.Null[time.Time] ` + "`db:\"updated\"`" + `
}
// TableName maps the fixture to the test schema.
func (Item) TableName() string { return "items" }
`
	if err := os.WriteFile(filepath.Join(dir, "item.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL, created DATETIME NOT NULL, updated DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{false, true} {
		if err := runSync(testCatalogDB(db), dir, false, syncOutput{native: true, check: check}); err != nil {
			t.Fatal(err)
		}
	}
	runGeneratedApp(t, dir, "sqlite")
}
