package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// schemaCommand sends requested patches to standard output for piping or review.
func schemaCommand(command string, args []string) error {
	return schemaCommandTo(command, args, os.Stdout)
}

// schemaCommandTo keeps diagnostic errors separate from the patch stream.
func schemaCommandTo(command string, args []string, out io.Writer) error {
	return schemaCommandWithOutput(command, args, out, os.Stderr)
}

// TestSchemaWorkflow exercises one-time scaffolding, source discovery and regeneration after migrations.
func TestSchemaWorkflow(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { schemaWorkflow(t, sqlite.Open(filepath.Join(t.TempDir(), "app.db"))) })
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) { schemaWorkflow(t, postgres.Open(dsn)) })
	}
}

// schemaWorkflow isolates the real database catalogs before compiling the generated app.
func schemaWorkflow(t *testing.T, dialect gorm.Dialector) {
	t.Helper()
	db, err := gorm.Open(dialect)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(1)
	db = db.Begin()
	if db.Error != nil {
		t.Fatal(db.Error)
	}
	defer db.Rollback()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sql := func(q string) { t.Helper(); must(db.Exec(q).Error) }
	if dialect.Name() == "postgres" {
		n := fmt.Sprintf("orm_sync_%d", time.Now().UnixNano())
		sql("CREATE SCHEMA " + n)
		sql("SET LOCAL search_path TO " + n)
	}
	checkRoleDeclarations(t, db)
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "domain", "uptime")
	model := func(n string) string { return filepath.Join(dir, n+".go") }
	read := func(path string) string { t.Helper(); data, err := os.ReadFile(path); must(err); return string(data) }
	write := func(path, data string) { t.Helper(); must(os.WriteFile(path, []byte(data), 0644)) }
	sql("CREATE TABLE monitors (id INTEGER PRIMARY KEY, name TEXT NOT NULL)")
	sql("CREATE TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL)")
	checkModelCollection(t, db, false)
	sql("CREATE TABLE settings (id INTEGER PRIMARY KEY, monitor_id INTEGER)")
	sql("CREATE TABLE audits (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL, check_id INTEGER NOT NULL)")
	for _, table := range []string{"monitors", "checks", "settings", "audits"} {
		must(scaffold(testCatalogDB(db), dir, table, ""))
	}
	if err := scaffold(testCatalogDB(db), dir, "monitors", ""); err == nil {
		t.Fatal("overwrote existing model")
	}
	manual := "\n// Label is the name shown on the status page.\nfunc (m Monitor) Label() string { return m.Name }\n"
	repo := "\n// Active is a hand-written repository method.\nfunc (m *MonitorTable) Active() bool { return true }\n"
	write(model("monitor"), read(model("monitor"))+manual+repo)
	must(syncModels(db, root))
	if strings.Contains(read(model("monitor")), blockStart) || strings.Contains(read(model("check")), blockStart) {
		t.Fatal("inferred a relationship from a column name")
	}
	sql("ALTER TABLE checks ADD COLUMN probe_ref INTEGER")
	checkLogicalWorkflow(t, db, root, dir)
	sql("DROP TABLE checks")
	sql("CREATE TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL REFERENCES monitors(id))")
	checkModelCollection(t, db, true)
	sql("DROP TABLE settings")
	sql("CREATE TABLE settings (id INTEGER PRIMARY KEY, monitor_id INTEGER UNIQUE REFERENCES monitors(id))")
	must(syncModels(db, root))
	first := read(model("monitor"))
	check := read(model("check"))
	setting := read(model("setting"))
	if !hasField(first, "Checks", "[]Check") || !hasField(first, "Setting", "*Setting") || !strings.Contains(first, manual+repo) || !strings.Contains(check, "Monitor *Monitor") || !strings.Contains(setting, "Monitor *Monitor") || strings.Contains(read(model("audit")), blockStart) {
		t.Fatal(first, check, setting)
	}
	// Renaming both the directory and the file must not require a registry edit.
	next := filepath.Join(root, "internal", "moved")
	must(os.MkdirAll(next, 0755))
	previousStore := model("store_gen")
	generatedBeforeMove := read(previousStore)
	for _, f := range []string{"monitor", "check", "setting", "audit"} {
		must(os.Rename(model(f), filepath.Join(next, f+".go")))
	}
	dir = next
	must(os.Rename(model("monitor"), model("endpoints")))
	generated := generatedBeforeMove
	must(syncModels(db, root))
	if _, err := os.Stat(previousStore); !os.IsNotExist(err) {
		t.Fatal("orphaned generated store", err)
	}
	must(syncModels(db, root))
	if first != read(model("endpoints")) || generated != read(model("store_gen")) {
		t.Fatal("regeneration changed source")
	}
	write(model("store_test"), `package uptime
import ("testing";"github.com/glebarez/sqlite";"gorm.io/gorm")
func TestGenerated(t *testing.T) {
 db,err:=gorm.Open(sqlite.Open(":memory:"));if err!=nil{t.Fatal(err)}
 for _,q:=range []string{"CREATE TABLE monitors (id INTEGER PRIMARY KEY, name TEXT NOT NULL)","CREATE TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL REFERENCES monitors(id))","CREATE TABLE settings (id INTEGER PRIMARY KEY, monitor_id INTEGER UNIQUE REFERENCES monitors(id))","INSERT INTO monitors VALUES(1,'edge')","INSERT INTO checks VALUES(1,1)","INSERT INTO settings VALUES(1,NULL),(2,1)"} {if err:=db.Exec(q).Error;err!=nil{t.Fatal(err)}}
 s:=NewStore(db)
 rows,err:=s.Monitors.With(s.Monitors.Checks.With(s.Checks.Monitor)).With(s.Monitors.Setting).All(t.Context())
 if err!=nil||len(rows)!=1||len(rows[0].Checks)!=1||rows[0].Checks[0].Monitor.Label()!="edge"||rows[0].Setting.ID!=2{t.Fatal(rows,err)}
 sets,err:=s.Settings.With(s.Settings.Monitor).All(t.Context())
 if err!=nil||len(sets)!=2||sets[0].Monitor!=nil||sets[1].Monitor==nil{t.Fatal(sets,err)}
}`)
	runGeneratedApp(t, root, dialect.Name())
	// Explicit names replace the inferred pair without editing any repo methods.
	custom := "\n// Relationships names the monitor's check history.\nfunc (Monitor) Relationships(s *Store) { orm.HasMany(s.Monitors.History, s.Checks.MonitorID, s.Checks.Owner) }\n"
	text := strings.Replace(first, "package uptime", "package uptime\n\nimport \"github.com/goforj/orm/gorm\"", 1)
	write(model("endpoints"), text+custom)
	must(syncModels(db, root))
	if body := read(model("endpoints")); !hasField(body, "History", "[]Check") || hasField(body, "Checks", "[]Check") || !strings.Contains(body, manual+repo) {
		t.Fatal(body)
	}
	if body := read(model("check")); !strings.Contains(body, "Owner *Monitor") || strings.Contains(body, "Monitor *Monitor") {
		t.Fatal(body)
	}
	// Remove both the physical FK and the custom rule. Unrelated source survives.
	write(model("endpoints"), strings.Replace(read(model("endpoints")), custom, "", 1))
	sql("DROP TABLE checks")
	sql("CREATE TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL)")
	must(syncModels(db, root))
	if strings.Contains(read(model("check")), blockStart) || strings.Contains(read(model("endpoints")), "History []Check") {
		t.Fatal("stale generated fields")
	}
}

// TestDiscoveryErrors protects handwritten source when a migration introduces an ambiguous mapping.
func TestDiscoveryErrors(t *testing.T) {
	root := t.TempDir()
	dbFile := filepath.Join(root, "app.db")
	db, err := gorm.Open(sqlite.Open(dbFile))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ORM_DATABASE", dbFile)
	dir := filepath.Join(root, "internal", "store")
	must(db.Exec("CREATE TABLE users(id INTEGER PRIMARY KEY)").Error)
	must(db.Exec("CREATE TABLE tickets(id INTEGER PRIMARY KEY)").Error)
	for _, table := range []string{"users", "tickets"} {
		must(schemaCommand("make:model", []string{"-dir", dir, "-table", table}))
	}
	must(schemaCommand("sync", []string{"-store", "-dir", root}))
	// A new column can introduce the key and both navigations in one migration.
	must(db.Exec("ALTER TABLE tickets ADD COLUMN author_id INTEGER REFERENCES users(id)").Error)
	must(schemaCommand("sync", []string{"-dir", root}))
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, path))
		must(err)
		return string(data)
	}
	ticket, user, store := read("ticket.go"), read("user.go"), read("store_gen.go")
	if !strings.Contains(ticket, "AuthorID *int64") || !hasField(ticket, "User", "*User") {
		t.Fatal(ticket)
	}
	must(db.Exec("ALTER TABLE tickets ADD COLUMN reviewer_id INTEGER REFERENCES users(id)").Error)
	if err := syncModels(db, root); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal("two competing inverses", err)
	}
	if read("ticket.go") != ticket || read("user.go") != user || read("store_gen.go") != store {
		t.Fatal("partial write after ambiguous migration")
	}
	must(db.Exec("CREATE TABLE pairs(x INTEGER,y INTEGER,PRIMARY KEY(x,y))").Error)
	if err := scaffold(testCatalogDB(db), dir, "pairs", "Pair"); err == nil || !strings.Contains(err.Error(), "NOT NULL") {
		t.Fatal("ambiguous nullable composite key", err)
	}
}

// hasField checks a Go field independently of gofmt's column alignment.
func hasField(src, name, typ string) bool {
	for _, line := range strings.Split(src, "\n") {
		parts := strings.Fields(line)
		if len(parts) == 2 && parts[0] == name && parts[1] == typ {
			return true
		}
	}
	return false
}

// runGeneratedApp compiles and runs the app using the locally generated store.
func runGeneratedApp(t *testing.T, root, driver string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	mod := fmt.Sprintf("module example.com/app\n\ngo 1.25.0\n\nrequire github.com/goforj/orm/gorm v0.0.0\nreplace github.com/goforj/orm/gorm => %s\n", filepath.ToSlash(filepath.Join(wd, "../../gorm")))
	mod += fmt.Sprintf("replace github.com/goforj/orm => %s\n", filepath.ToSlash(filepath.Join(wd, "../..")))
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-mod=mod", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "ORM_TEST_DRIVER="+driver)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated app: %v\n%s", err, out)
	}
}

// checkLogicalWorkflow adds and removes a declaration on an existing app without migrating its schema.
func checkLogicalWorkflow(t *testing.T, db *gorm.DB, root, dir string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		must(err)
		return string(b)
	}
	write := func(name, src string) { t.Helper(); must(os.WriteFile(filepath.Join(dir, name), []byte(src), 0644)) }
	original := read("monitor.go")
	src := strings.Replace(original, "package uptime", "package uptime\n\nimport \"github.com/goforj/orm/gorm\"", 1)
	write("monitor.go", src+`
	// Relationships describes links that the database does not enforce.
	func (Monitor) Relationships(s *Store) {
		s.HasMany(s.Monitors.Checks, s.Checks.ProbeRef, s.Checks.Monitor)
		s.HasMany(s.Checks.Audits, s.Audits.CheckID, s.Audits.Check)
		orm.HasOne(s.Monitors.Setting, s.Monitors.ID, orm.Nullable(s.Settings.MonitorID), s.Settings.Monitor)
	}
`)
	must(syncModels(db, root))
	check := read("check.go")
	if !hasField(check, "ProbeRef", "*int64") || !hasField(check, "Monitor", "*Monitor") || !hasField(read("monitor.go"), "Checks", "[]Check") {
		t.Fatal(check)
	}
	must(syncModels(db, root))
	if read("check.go") != check {
		t.Fatal("logical keys changed on second sync")
	}
	declaration := read("monitor.go")
	bad := strings.Replace(declaration, "s.Checks.ProbeRef,", "s.Audits.CheckID,", 1)
	write("monitor.go", bad)
	index := strings.Index(bad, "s.Audits.CheckID,")
	line := strings.Count(bad[:index], "\n") + 1
	col := index - strings.LastIndex(bad[:index], "\n")
	want := fmt.Sprintf("%s:%d:%d: HasMany key Audit.CheckID belongs to Audit; inverse Check.Monitor requires a key on Check", filepath.Join(dir, "monitor.go"), line, col)
	before := map[string]string{}
	entries, err := os.ReadDir(dir)
	must(err)
	for _, entry := range entries {
		before[entry.Name()] = read(entry.Name())
	}
	if err := syncModels(db, root); err == nil || err.Error() != want {
		t.Fatalf("expected %s, got %v", want, err)
	}
	for name, data := range before {
		if read(name) != data {
			t.Fatalf("failed sync wrote %s", name)
		}
	}
	t.Logf("rejected declaration: %s", strings.TrimPrefix(want, root+string(os.PathSeparator)))
	write("monitor.go", declaration)
	fixture, err := os.ReadFile("testdata/unconstrained/store_test.go")
	must(err)
	write("store_test.go", string(fixture))
	runGeneratedApp(t, root, db.Dialector.Name())
	must(os.Remove(filepath.Join(dir, "store_test.go")))
	write("monitor.go", original)
	must(syncModels(db, root))
	if strings.Contains(read("check.go"), blockStart) || strings.Contains(read("setting.go"), blockStart) {
		t.Fatal("removed logical declaration left stale fields")
	}
}

// TestMissingDeclaredKeys checks diagnostics before sync can introduce unusable fields.
func TestMissingDeclaredKeys(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE checks (id INTEGER PRIMARY KEY, probe_ref INTEGER, label TEXT NOT NULL, source_key INTEGER, source__key INTEGER)").Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, typ, message string
		fields             []field
	}{
		{"ProbeRef", "int64", "orm.Nullable", nil},
		{"AbsentID", "int64", "no column", nil},
		{"Label", "int64", "must be an integer", nil},
		{"SourceKey", "*int64", "both map", nil},
		{"ProbeRef", "*int64", "use that field", []field{{Name: "MonitorID", Type: "*int64", SQL: "probe_ref", Kind: "scalar"}}},
	} {
		t.Run(tc.message, func(t *testing.T) {
			m := model{Name: "Check", SQL: "checks", Fields: tc.fields, ExplicitKeys: map[string]string{tc.name: tc.typ}}
			if err := resolveDeclaredKeys(testCatalogDB(db), &m); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %s: %v", tc.message, err)
			}
		})
	}
}

// TestExternalKeyAfterMigration checks that sync adds only the scalar across a package boundary.
func TestExternalKeyAfterMigration(t *testing.T) {
	root := t.TempDir()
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
	for _, spec := range []struct{ pkg, table string }{{"accounts", "users"}, {"uptime", "monitors"}} {
		if err := db.Exec("CREATE TABLE " + spec.table + " (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatal(err)
		}
		if err := scaffold(testCatalogDB(db), filepath.Join(root, spec.pkg), spec.table, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("ALTER TABLE monitors ADD COLUMN owner_id INTEGER REFERENCES users(id)").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := syncModels(db, root); err != nil {
			t.Fatal(err)
		}
	}
	src, err := os.ReadFile(filepath.Join(root, "uptime", "monitor.go"))
	if err != nil || !hasField(string(src), "OwnerID", "*int64") || strings.Contains(string(src), "User") {
		t.Fatal(string(src), err)
	}
}

// TestModelQuerySync exercises opt-in conversion, regeneration and a nullable one-to-one relationship.
func TestModelQuerySync(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	pool, err := db.DB()
	must(err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	must(db.Exec("CREATE TABLE users(id INTEGER PRIMARY KEY)").Error)
	must(db.Exec("CREATE TABLE profiles(id INTEGER PRIMARY KEY, user_id INTEGER UNIQUE REFERENCES users(id))").Error)
	for _, table := range []string{"users", "profiles"} {
		must(scaffold(testCatalogDB(db), dir, table, ""))
	}
	must(syncModels(db, dir))
	query := filepath.Join(dir, "queries_gen.go")
	legacy := filepath.Join(dir, "store_gen.go")
	must(os.WriteFile(query, []byte("package example\n"), 0644))
	if err := syncMappings(db, dir, true); err == nil || !strings.Contains(err.Error(), "does not own") {
		t.Fatal("overwrote handwritten queries", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatal("partial conversion", err)
	}
	must(os.Remove(query))
	must(syncMappings(db, dir, true))
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("expected model-only output", err)
	}
	bindings, err := os.ReadFile(query)
	must(err)
	for _, name := range []string{"User", "Profile"} {
		if !bytes.Contains(bindings, []byte("func ("+name+") Query(")) {
			t.Fatalf("missing %s query in shared file", name)
		}
	}
	userFile := filepath.Join(dir, "user.go")
	first, err := os.ReadFile(userFile)
	must(err)
	if bytes.Contains(first, []byte("func (User) Query(")) {
		t.Fatal("query still in model", string(first))
	}
	// Simulate a checkout with inline bindings and a helper the app added afterwards.
	must(os.Remove(query))
	first = bytes.Replace(first, []byte("package accounts\n"), []byte("package accounts\n\nimport \""+compatImport+"\"\n"), 1)
	helper := "\n// WithDetails loads the profile used on an account page.\nfunc (u User) WithDetails() orm.Load[User,int64] { return u.WithProfile() }\n"
	inline := "\n" + queryBegin + "\nfunc (User) Query() {}\n" + queryEnd + "\n"
	must(os.WriteFile(userFile, append(bytes.Clone(first), []byte(inline+helper)...), 0644))
	first = append(first, []byte(helper)...)
	for range 2 {
		must(syncModels(db, dir))
		second, err := os.ReadFile(userFile)
		must(err)
		if !bytes.Equal(first, second) {
			t.Fatal("migration changed handwritten source", string(second))
		}
		current, err := os.ReadFile(query)
		must(err)
		if !bytes.Equal(bindings, current) {
			t.Fatal("regenerated package bindings differ", string(current))
		}
	}
	must(os.WriteFile(filepath.Join(dir, "model_test.go"), []byte(`package accounts
import ("testing";"github.com/glebarez/sqlite";"gorm.io/gorm")
func TestQueries(t *testing.T) {
	db,err:=gorm.Open(sqlite.Open(":memory:")); if err!=nil{t.Fatal(err)}
	for _,q:= range []string{"CREATE TABLE users(id INTEGER PRIMARY KEY)","CREATE TABLE profiles(id INTEGER PRIMARY KEY,user_id INTEGER)","INSERT INTO users VALUES (1),(2)","INSERT INTO profiles VALUES (3,1),(4,NULL)"} {if err:=db.Exec(q).Error;err!=nil{t.Fatal(err)}}
	users,err:=User{}.Query(db).With(User{}.WithDetails()).All(t.Context());if err!=nil || len(users)!=2 || users[0].Profile==nil || users[0].Profile.ID!=3 || users[1].Profile!=nil {t.Fatal(users,err)}
	profiles,err:=Profile{}.Query(db).With(Profile{}.WithUser()).All(t.Context());if err!=nil || len(profiles)!=2 || profiles[0].User==nil || profiles[0].User.ID!=1 || profiles[1].User!=nil {t.Fatal(profiles,err)}
}`), 0644))
	runGeneratedApp(t, dir, "sqlite")
}

// checkModelCollection exercises the same model declaration before and after a constraint is added.
func checkModelCollection(t *testing.T, db *gorm.DB, constrained bool) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "uptime")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"monitors", "checks"} {
		must(scaffold(testCatalogDB(db), dir, name, ""))
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		must(err)
		return string(data)
	}
	write := func(name, src string) { t.Helper(); must(os.WriteFile(filepath.Join(dir, name), []byte(src), 0644)) }
	original := read("monitor.go")
	declared := strings.Replace(original, "package uptime", "package uptime\nimport \""+compatImport+"\"", 1) + "\nfunc (Monitor) Relationships(r orm.Relationships) { r.HasMany(Check{}.MonitorID, \"History\") }\n"
	write("monitor.go", declared)
	must(syncMappings(db, dir, true))
	query := read("queries_gen.go")
	if !hasField(read("monitor.go"), "History", "[]Check") || !hasField(read("check.go"), "Monitor", "*Monitor") ||
		!strings.Contains(query, "(q MonitorQuery) WithHistory(") || !strings.Contains(query, "(q CheckQuery) WithMonitor(") {
		t.Fatal("incomplete bindings", query)
	}
	generated := read("monitor.go")
	must(syncModels(db, dir))
	if read("queries_gen.go") != query || read("monitor.go") != generated {
		t.Fatal("unstable generation")
	}
	write("monitor.go", original)
	must(syncModels(db, dir))
	if hasField(read("check.go"), "Monitor", "*Monitor") != constrained || strings.Contains(read("queries_gen.go"), "WithHistory") {
		t.Fatal("stale inverse or query")
	}
}

// TestCollectionCatalog checks model declarations against existing mapped columns and constraints.
func TestCollectionCatalog(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE checks(id INTEGER PRIMARY KEY, probe_ref INTEGER, label TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	parent := &model{Name: "Monitor", SQL: "monitors", KeySQL: "id"}
	decl := declaredLink{parent: parent, name: "History", key: "MonitorID", inverse: "Monitor"}
	for _, tc := range []struct {
		name, column string
		decls        []declaredLink
		rows         []foreignKey
		want         string
	}{
		{"nullable mapped column", "probe_ref", []declaredLink{decl}, nil, ""},
		{"existing constraint", "probe_ref", []declaredLink{decl}, []foreignKey{{Column: "probe_ref", Target: "monitors"}}, ""},
		{"missing key", "monitor_id", []declaredLink{decl}, nil, "needs Check.MonitorID"},
		{"wrong column type", "label", []declaredLink{decl}, nil, "must be an integer"},
		{"different parent", "probe_ref", []declaredLink{decl}, []foreignKey{{Column: "probe_ref", Target: "users"}}, "conflicts"},
		{"unique constraint", "probe_ref", []declaredLink{decl}, []foreignKey{{Column: "probe_ref", Target: "monitors", UniqueKey: true}}, "conflicts"},
		{"competing constraints", "probe_ref", []declaredLink{decl}, []foreignKey{{Column: "probe_ref", Target: "monitors"}, {Column: "probe_ref", Target: "monitors"}}, "conflicts"},
		{"two collections", "probe_ref", []declaredLink{decl, {parent: parent, name: "OtherChecks", key: "MonitorID", inverse: "Monitor"}}, nil, "conflicts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := &model{Name: "Check", SQL: "checks", Fields: []field{{Name: "MonitorID", SQL: tc.column, Kind: "scalar", Type: "*int64"}}}
			rows, err := declaredKeys(testCatalogDB(db), child, tc.decls, tc.rows)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(rows, err)
				}
				return
			}
			if err != nil || len(rows) != 1 || rows[0].Required || rows[0].collection != "History" || rows[0].Column != "probe_ref" {
				t.Fatal(rows, err)
			}
		})
	}
	child := &model{Name: "Check", SQL: "checks", Fields: []field{{Name: "Reference", SQL: "probe_ref", Kind: "scalar", Type: "*int64"}}}
	decl.key = "ProbeRef"
	if _, err := declaredKeys(testCatalogDB(db), child, []declaredLink{decl}, nil); err == nil || !strings.Contains(err.Error(), "use Check.Reference") {
		t.Fatal(err)
	}

}

// checkRoleDeclarations compiles an app with two independent paths to User and an unconstrained profile.
func checkRoleDeclarations(t *testing.T, db *gorm.DB) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "accounts")
	for _, sql := range []string{
		"CREATE TABLE users (id INTEGER PRIMARY KEY)",
		"CREATE TABLE follows (id INTEGER PRIMARY KEY, follower_id INTEGER NOT NULL, followed_id INTEGER NOT NULL)",
		"CREATE TABLE tickets (id INTEGER PRIMARY KEY, created_by_id INTEGER NOT NULL, assigned_to_id INTEGER)",
		"CREATE TABLE profiles (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, reviewed_at TIMESTAMP)",
	} {
		must(db.Exec(sql).Error)
	}
	for _, table := range []string{"users", "tickets", "profiles", "follows"} {
		must(scaffold(testCatalogDB(db), dir, table, ""))
	}
	path := filepath.Join(dir, "user.go")
	src, err := os.ReadFile(path)
	must(err)
	user := strings.Replace(string(src), "package accounts", "package accounts\nimport \""+compatImport+"\"", 1)
	user += `
// Relationships separates tickets a user created from tickets assigned to them.
func (u User) Relationships(r orm.Relationships) {
	r.ManyToMany(User{}, Follow{}.FollowerID, Follow{}.FollowedID, u.Following)
	r.HasOne(Profile{}.UserID)
	r.HasMany(Ticket{}.CreatedByID,u.CreatedTickets)
	r.HasMany(Ticket{}.AssignedToID,u.AssignedTickets)
}
`
	must(os.WriteFile(path, []byte(user), 0644))
	must(syncModels(db, dir))
	fixture, err := os.ReadFile("testdata/modelrelations/roles_test.go")
	must(err)
	must(os.WriteFile(filepath.Join(dir, "roles_test.go"), fixture, 0644))
	runGeneratedApp(t, dir, db.Dialector.Name())
}

// TestMorphColumns prevents ambiguous owner keys and mismatched discriminator mappings before writing files.
func TestMorphColumns(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL, owner_kind TEXT NOT NULL, optional_kind TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	parent := &model{Name: "Monitor", SQL: "monitors", KeySQL: "id"}
	link := declaredLink{parent: parent, name: "Notes", key: "OwnerID", kindField: "OwnerKind", kindValue: "monitor"}
	key := field{Name: "OwnerID", SQL: "owner_id", Kind: "scalar", Type: "int64"}
	for _, tc := range []struct {
		name, sql, typ, want string
		rows                 []foreignKey
	}{
		{"wrong Go type", "owner_kind", "int64", "mapped string field", nil},
		{"absent column", "unknown", "string", "missing discriminator column", nil},
		{"nullable discriminator", "optional_kind", "string", "non-null string", nil},
		{"conflicting foreign key", "owner_kind", "string", "conflicting polymorphic mapping", []foreignKey{{Column: "owner_id", Target: "checks"}}},
		{"duplicate stored kind", "owner_kind", "string", "conflicting polymorphic mapping", []foreignKey{{Column: "owner_id", kindColumn: "owner_kind", kindValue: "monitor"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := &model{Name: "Note", SQL: "notes", Fields: []field{key, {Name: "OwnerKind", SQL: tc.sql, Kind: "scalar", Type: tc.typ}}}
			if _, err := declaredKeys(testCatalogDB(db), child, []declaredLink{link}, tc.rows); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

// TestKeyPreflight keeps a bad key from replacing a working package during sync.
func TestKeyPreflight(t *testing.T) {
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "catalog.db")))
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"devices", "owners"} {
		if err := db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY)").Error; err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(dir, "devices.go")
	generated := filepath.Join(dir, "queries_gen.go")
	write := func(key string) []byte {
		data := []byte(fmt.Sprintf(`package inventory
type Device struct { ID %s }
func (Device) TableName() string {return "devices"}
type Owner struct { ID int64 }
func (Owner) TableName() string {return "owners"}
type DeviceID = Identifier
type Identifier int64
type Small = Native
type Native int
`, key))
		if err := os.WriteFile(source, data, 0644); err != nil {
			t.Fatal(err)
		}
		return data
	}
	read := func(path string) []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write("DeviceID")
	for range 2 {
		if err := syncMappings(db, dir, true); err != nil {
			t.Fatal(err)
		}
	}
	before := read(generated)
	for _, key := range []string{"int", "Small", "uint64", "*int64", "[]byte"} {
		original := write(key)
		err := syncMappings(db, dir, true)
		if err == nil || !strings.Contains(err.Error(), "inventory.Device.ID") || !strings.Contains(err.Error(), "devices.id") || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "int64 or string") {
			t.Fatalf("%s: %v", key, err)
		}
		if !bytes.Equal(before, read(generated)) || !bytes.Equal(original, read(source)) {
			t.Fatalf("sync changed files for %s", key)
		}
	}
}

// testCatalogDB shares the fixture connection so in-memory SQLite schemas remain visible.
func testCatalogDB(db *gorm.DB) *catalog {
	conn := db.Statement.ConnPool.(interface {
		Query(string, ...any) (*sql.Rows, error)
	})
	return &catalog{query: conn.Query, dialect: db.Dialector.Name()}
}

// syncModels exercises compatibility with packages created by the original store generator.
func syncModels(db *gorm.DB, root string) error { return syncMappings(db, root, false) }

// syncMappings chooses a legacy output for fixtures that compile against the root runtime.
func syncMappings(db *gorm.DB, root string, queries bool) error {
	return runSync(testCatalogDB(db), root, queries, syncOutput{store: !queries})
}

// scaffold writes a model once. TableName lets later runs discover it after a move.
func scaffold(db *catalog, dir, table, name string) error {
	return scaffoldModel(db, dir, table, name, false)
}
