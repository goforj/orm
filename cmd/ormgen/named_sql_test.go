package main

import (
	"bytes"
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite"
)

// TestNamedSQLSync checks that sqlc diagnostics and stale methods participate in sync.
func TestNamedSQLSync(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "app.db")
	t.Setenv("ORM_DATABASE", db)
	schema, err := os.ReadFile("../../integration/catalog/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open(sqlite.DriverName, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"accounts.sql", "account.go"} {
		data, err := os.ReadFile("../../integration/examples/models/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	flags := []string{"-native", "-dir", dir}
	if err := schemaCommand("sync", flags); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	generated := read()
	if !bytes.HasPrefix(generated, []byte(modelSQLHeader)) || bytes.HasPrefix(generated, []byte(syncHeader)) {
		t.Fatal("an older generator could replace the model SQL bindings")
	}
	// An upgrade must work without deleting a previously generated file.
	previous := bytes.Replace(generated, []byte(modelSQLHeader), []byte(syncHeader), 1)
	if err := os.WriteFile(filepath.Join(dir, "queries_gen.go"), previous, 0600); err != nil {
		t.Fatal(err)
	}
	if err := schemaCommand("sync", flags); err != nil || !bytes.Equal(read(), generated) {
		t.Fatal("could not upgrade existing model SQL bindings", err)
	}
	want, err := os.ReadFile("../../integration/examples/models/queries_gen.go")
	if err != nil || !bytes.Equal(generated, want) {
		t.Fatal("regenerate the SQL example", err)
	}
	if err := schemaCommand("sync", append(flags, "-check")); err != nil {
		t.Fatal(err)
	}
	writeApp := func(src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package models\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ code, conflict string }{
		{"type AccountTaggedQuery struct{}", "AccountTaggedQuery"},
		{"const AccountSummaryParams = 1", "AccountSummaryParams"},
		{"var orm = 0", "import name orm"},
		{`import AccountTaggedQuery "errors"
var _ = AccountTaggedQuery.New`, "AccountTaggedQuery"},
		{"func () Tagged() {}", "requires exactly one receiver"},
		{"func (a (AccountQuery)) Tagged() {}", "AccountQuery.Tagged"},
		{"type Custom = AccountQuery\nfunc (q *Custom) Tagged() {}", "AccountQuery.Tagged"},
		{"func (AccountQuery) Tagged() {}", "AccountQuery.Tagged"},
		{"func (*AccountQuery) Tagged() {}", "AccountQuery.Tagged"},
		{"func (AccountTaggedQuery) All() {}", "AccountTaggedQuery.All"},
		{"func (AccountSummary) TagCount() {}", "AccountSummary.TagCount"},
		{"func (*AccountSummaryParams) TenantID() {}", "AccountSummaryParams.TenantID"},
		{"type Search = AccountTaggedQuery\nfunc (*Search) label() {}", "AccountTaggedQuery.label"},
		{"func (AccountSummaryQuery) params() {}", "AccountSummaryQuery.params"},
	} {
		writeApp(tc.code)
		for _, mode := range [][]string{nil, {"-check"}, {"-diff"}} {
			if err := schemaCommand("sync", append(flags, mode...)); err == nil || !strings.Contains(err.Error(), tc.conflict) {
				t.Fatalf("sync %v with %q: expected conflict %q, got %v", mode, tc.code, tc.conflict, err)
			}
			if !bytes.Equal(read(), generated) {
				t.Fatal("conflict overwrote the last good bindings")
			}
		}
	}
	writeApp(`type AnotherQuery struct{}
func (AnotherQuery) Tagged() {}
func (*AccountQuery) Custom() {}`)
	if err := schemaCommand("sync", append(flags, "-check")); err != nil {
		t.Fatalf("unrelated declarations must remain available: %v", err)
	}
	path := filepath.Join(dir, "accounts.sql")
	legacy := filepath.Join(dir, "account.sql")
	if err := os.WriteFile(legacy, []byte("-- name: Other :many\nSELECT * FROM accounts;"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "account.sql and accounts.sql both generate Account") {
		t.Fatal("expected duplicate model ownership", err)
	}
	if !bytes.Equal(read(), generated) {
		t.Fatal("ambiguous model ownership overwrote the last good bindings")
	}
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	for stmt, detail := range map[string]string{
		"-- name: UnionEmbed :many\nSELECT sqlc.embed(a) FROM accounts a UNION ALL SELECT a.id, a.tenant_id, b.name, a.version, a.deleted_at FROM accounts a JOIN accounts b ON b.id=2;": "cannot trace sqlc.embed to one row of accounts",
		"-- name: DerivedEmbed :many\nSELECT sqlc.embed(accounts) FROM (SELECT a.id,a.tenant_id,b.name,a.version,a.deleted_at FROM accounts a JOIN accounts b ON b.id=2) accounts;":      "cannot trace sqlc.embed to one row of accounts",
		"-- name: Mixed :many\nSELECT a.id, a.tenant_id, b.name, a.version, a.deleted_at FROM accounts a JOIN accounts b ON b.id=2;":                                                     "Mixed: cannot map Account",
		"-- name: Mixed :one\nSELECT a.id, a.tenant_id, b.name, a.version, a.deleted_at FROM accounts a LEFT JOIN accounts b ON b.id=2;":                                                 "Mixed: cannot map Account",
		"-- name: Joined :many\nSELECT a.name, a.id, a.tenant_id, a.version, a.deleted_at FROM accounts a JOIN profiles p ON p.account_id=a.id;":                                         `a."id", a."tenant_id", a."name", a."version", a."deleted_at"`,
		"-- name: OptionalAccount :many\nSELECT a.* FROM profiles p LEFT JOIN accounts a ON a.id = p.account_id;":                                                                        "accounts.sql: OptionalAccount: Account has a nullable key in this result. Use sqlc.embed",
		"-- name: Swapped :many\nSELECT name, id, tenant_id, version, deleted_at FROM accounts;":                                                                                         `to return Account, select the mapped columns in this order: "id", "tenant_id", "name", "version", "deleted_at"`,
		"-- name: Summary :one\nSELECT missing FROM accounts;":                                                                                                                           "accounts.sql:2",
		"-- name: Custom :many\nSELECT * FROM accounts;":                                                                                                                                 "AccountQuery.Custom",
		"-- name: ByID :one\nSELECT * FROM accounts;":                                                                                                                                    "method already exists",
		"-- name: Remove :exec\nSELECT id FROM accounts;":                                                                                                                                "expected INSERT",
	} {
		if err := os.WriteFile(path, []byte(stmt), 0600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range [][]string{nil, {"-check"}, {"-diff"}} {
			err := schemaCommand("sync", append(flags, mode...))
			if err == nil || !strings.Contains(err.Error(), detail) {
				t.Fatalf("sync %v with %q: %v", mode, stmt, err)
			}
			if !bytes.Equal(read(), generated) {
				t.Fatal("failed sync overwrote bindings")
			}
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := schemaCommand("sync", append(flags, "-check")); err == nil {
		t.Fatal("stale methods not reported")
	}
	if err := schemaCommand("sync", flags); err != nil {
		t.Fatal(err)
	}
	if data := read(); bytes.Contains(data, []byte("AccountSummary")) || !bytes.HasPrefix(data, []byte(syncHeader)) {
		t.Fatal("stale method or model SQL header survived sync")
	}
}

// TestSQLReadSlots pins both sqlc layouts for a named filter followed by LIMIT ?.
// The driver needs two sequential slots even when both inputs have the same type.
func TestSQLReadSlots(t *testing.T) {
	var id, limit sqlColumn
	id.Name, limit.Name = "id", "limit"
	id.Type.Name, limit.Type.Name = "integer", "integer"
	id.NotNull, limit.NotNull = true, true
	for _, tc := range []struct {
		name          string
		first, second int
		wantError     string
	}{
		{"sequential", 1, 2, ""},
		{"nonsequential first slot", 2, 1, "parameter 1 uses slot 2"},
		{"repeated slot", 1, 1, "parameter 2 uses slot 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stmt := sqlStatement{Name: "Mixed", Params: []sqlParam{
				{Number: tc.first, Column: id},
				{Number: tc.second, Column: limit},
			}}
			var methods sqlMethods
			args, err := stmt.arguments(&methods, model{Name: "Account"}, "sqlite", nil, true, false)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || !strings.Contains(err.Error(), "use sequential placeholders") {
					t.Fatalf("expected slot diagnostic %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil || args.args != ", q.params.ID, q.params.Limit" {
				t.Fatalf("expected ID before Limit, got %q, %v", args.args, err)
			}
		})
	}
}

// TestNamedSQLOwners keeps the declared table distinct from an inferred plural or report.
func TestNamedSQLOwners(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec("CREATE TABLE people (id INTEGER PRIMARY KEY); CREATE TABLE _schema (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	db := &catalog{dialect: "sqlite", query: pool.Query}
	person := model{Name: "Person", SQL: "people", Fields: []field{{Name: "ID", SQL: "id", Kind: "scalar", Type: "int64"}}}
	entry := person
	entry.SQL = "_schema"
	const selectAll = "-- name: Everyone :many\nSELECT * FROM people;"
	const modelRead = "func (q PersonQuery) Everyone() PersonEveryoneQuery"
	for _, tc := range []struct {
		name, file, text, want, failure string
		owners                          []model
		legacy                          bool
	}{
		{"declared table", "people.sql", selectAll, modelRead, "", []model{person}, false},
		{"sqlc schema filename", "_schema.sql", "-- name: Everyone :many\nSELECT * FROM _schema;", modelRead, "", []model{entry}, false},
		{"model CTE uses writer", "people.sql", "-- name: Ranked :many\nWITH p AS (SELECT id FROM people) SELECT id FROM p;", "func (q PersonQuery) Ranked(ctx context.Context)", "", []model{person}, false},
		{"SQL input overlaps generated field", "people.sql", "-- name: Filtered :many\nSELECT * FROM people WHERE id = sqlc.arg(source) AND CAST(id AS TEXT) = CAST(sqlc.arg(arg1) AS TEXT);", "func (q PersonQuery) Filtered(sourceValue int64, arg1 string)", "", []model{person}, false},
		{"model filename", "person.sql", selectAll, modelRead, "", []model{person}, false},
		{"unchanged mutation", "person.sql", "-- name: Remove :exec\nDELETE FROM people;", "func (q PersonQuery) Remove(ctx context.Context)", "", []model{person}, true},
		{"table mutation", "people.sql", "-- name: Remove :exec\nDELETE FROM people;", "func (q PersonQuery) Remove(ctx context.Context)", "", []model{person}, false},
		{"no guessed plural", "persons.sql", selectAll, "", "", []model{person}, false},
		{"ordinary script", "people.sql", "SELECT 1;", "", "", []model{person}, false},
		{"standalone marker", "people.sql", "-- orm:queries\n" + selectAll, "func (q PeopleQuery) Everyone(ctx context.Context)", "", []model{person}, true},
		{"nullable report", "report.sql", "-- orm:queries\n-- name: Members :many\nSELECT id AS member FROM people UNION ALL SELECT NULL FROM people;", "Member *int64", "", nil, false},
		{"required report", "report.sql", "-- orm:queries\n-- name: Members :many\nSELECT id AS member FROM people UNION ALL SELECT id FROM people;", "Member int64", "", nil, true},
		{"model precedence", "people.sql", selectAll, "func (q PeopleQuery) Everyone() PeopleEveryoneQuery", "", []model{person, {Name: "People", SQL: "other"}}, false},
		{"keyless table", "people.sql", selectAll, "", "requires a keyed model", []model{{Name: "Person", SQL: "people", Keyless: true}}, false},
		{"reserved query type", "people.sql", selectAll + "\n-- name: EveryoneQuery :one\nSELECT COUNT(*) AS total FROM people;", "", "check SQL file and statement names", []model{person}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.text), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := addNamedSQL(db, dir, &ast.File{Name: ast.NewIdent("app")}, tc.owners, nil, nil)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("expected %q, got %v", tc.failure, err)
				}
				return
			}
			if err != nil || tc.want == "" && len(got) != 0 || !strings.Contains(string(got), tc.want) {
				t.Fatalf("expected %q, got %s, %v", tc.want, got, err)
			}
			if len(got) > 0 {
				wantHeader := modelSQLHeader
				if tc.legacy {
					wantHeader = syncHeader
				}
				if !bytes.HasPrefix(got, []byte(wantHeader)) {
					t.Fatalf("wrong generator ownership header, want %q", wantHeader)
				}
			}
		})
	}
}

// TestSQLSlicesName covers both ordinary byte filters and packages that already
// use the standard library name or the first fallback for a different purpose.
func TestSQLSlicesName(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"", "slices"},
		{`import "slices"`, "slices"},
		{`import slices "example.com/data"`, "_slices"},
		{"var slices, _slices int", "__slices"},
	} {
		app, err := parser.ParseFile(token.NewFileSet(), "model.go", "package models\n"+tc.source, 0)
		if err != nil {
			t.Fatal(err)
		}
		methods := sqlMethods{app: app}
		if got := methods.usePackage("slices"); got != tc.want {
			t.Errorf("with %q got %q, want %q", tc.source, got, tc.want)
		}
	}
}

// TestSQLByteInput keeps the ordinary clone path free of aliases.
func TestSQLByteInput(t *testing.T) {
	var methods sqlMethods
	if got := methods.captureInput("token", "[]byte"); got != "token = slices.Clone(token)\n" {
		t.Fatal(got)
	}
}

// TestSQLInputName checks the identifiers used by both the receiver and its methods.
func TestSQLInputName(t *testing.T) {
	for _, tc := range []struct {
		field string
		used  []string
		read  bool
		want  string
	}{
		{"ID", nil, true, "id"},
		{"Source", nil, false, "source"},
		{"Rows", nil, false, "rows"},
		{"Source", nil, true, "sourceValue"},
		{"Rows", []string{"id"}, true, "rowsValue"},
		{"Slices", nil, true, "slicesValue"},
		{"New", nil, true, "newValue"},
		{"Captured", nil, true, "capturedValue"},
		{"Nil", nil, true, "nilValue"},
		{"Arg1", []string{"arg1"}, true, "arg1Value"},
		{"Source", []string{"sourceValue"}, true, "sourceValueValue"},
		{"Q", []string{"arg2"}, true, "arg2Value"},
		{"Status", nil, true, "status"},
		{"Type", nil, true, "arg1"},
		{"Ctx", nil, false, "arg1"},
		{"Err", nil, false, "arg1"},
		{"True", nil, false, "arg1"},
		{"False", nil, false, "arg1"},
		{"True", nil, true, "arg1"},
		{"False", []string{"arg2"}, true, "arg2Value"},
	} {
		if got := sqlInputName(tc.field, tc.used, tc.read); got != tc.want {
			t.Errorf("%s after %v (read=%t): got %s, want %s", tc.field, tc.used, tc.read, got, tc.want)
		}
	}
}

// TestSQLGroupSync checks a directory that starts with SQL alone and never owns a table.
func TestSQLGroupSync(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	root := t.TempDir()
	db := filepath.Join(root, "app.db")
	t.Setenv("ORM_DATABASE", db)
	schema, err := os.ReadFile("../../integration/catalog/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open(sqlite.DriverName, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// SQLite preserves column widths in sqlc metadata for joined projections.
	sized := strings.Replace(string(schema), "label TEXT NOT NULL", "label VARCHAR(80) NOT NULL", 1)
	if sized == string(schema) {
		t.Fatal("missing label column in the SQL fixture")
	}
	if _, err := pool.Exec(sized); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "analytics")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	flags := []string{"-native", "-dir", root}
	sync := func() {
		t.Helper()
		if err := schemaCommand("sync", flags); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "queries_gen.go")
	write("other.sql", []byte("-- name: Ignore :one\nSELECT missing FROM accounts;"))
	sync()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("unmarked file was processed", err)
	}
	src, err := os.ReadFile("../../integration/examples/analytics/dashboard.sql")
	if err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", src)
	sync()
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../integration/examples/analytics/queries_gen.go")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("regenerate analytics queries", err)
	}
	for _, tc := range []struct{ file, code, conflict string }{
		{"types.go", "type DashboardByTag struct{}", "DashboardByTag"},
		{"types.go", `import "example.com/app/DashboardQuery"`, "DashboardQuery"},
		{"dashboard_test.go", "type Dashboard struct{}", "Dashboard"},
		{"types.go", "const DashboardQuery = 0", "DashboardQuery"},
		{"methods.go", "func (*DashboardQuery) ByTag() {}", "DashboardQuery.ByTag"},
		{"methods.go", "type Alias = Dashboard\nfunc (Alias) Query() {}", "Dashboard.Query"},
		{"methods.go", "func (DashboardByTag) Label() {}", "DashboardByTag.Label"},
		{"methods.go", "func (*DashboardQuery) SQLGroup() {}", "DashboardQuery.SQLGroup"},
		{"methods.go", "func (DashboardQuery) db() {}", "DashboardQuery.db"},
	} {
		write(tc.file, []byte("package analytics\n"+tc.code+"\n"))
		for _, mode := range [][]string{nil, {"-check"}, {"-diff"}} {
			err := schemaCommand("sync", append(flags, mode...))
			if err == nil || !strings.Contains(err.Error(), tc.conflict) {
				t.Fatalf("sync %v with %s: want conflict %q, got %v", mode, tc.code, tc.conflict, err)
			}
			if after, err := os.ReadFile(target); err != nil || !bytes.Equal(after, got) {
				t.Fatal("conflicting declaration changed the last good report", err)
			}
		}
		if err := os.Remove(filepath.Join(dir, tc.file)); err != nil {
			t.Fatal(err)
		}
	}
	write("external_test.go", []byte("package analytics_test\ntype DashboardByTag struct{}\n"))
	if err := schemaCommand("sync", append(flags, "-check")); err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", []byte("-- orm:queries\n-- name: Query :many\nSELECT id FROM accounts;"))
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "DashboardQuery") {
		t.Fatal("expected a query type collision", err)
	}
	if after, err := os.ReadFile(target); err != nil || !bytes.Equal(after, got) {
		t.Fatal("name collision changed bindings", err)
	}
	write("dashboard.sql", src)
	write("doc.go", []byte("package reporting\n"))
	sync()
	if got, err := os.ReadFile(target); err != nil || !bytes.Contains(got, []byte("package reporting\n")) {
		t.Fatal("wrong package", err)
	}
	write("dashboard_.sql", src)
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "both generate") {
		t.Fatal("expected duplicate query group", err)
	}
	if err := os.Remove(filepath.Join(dir, "dashboard_.sql")); err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", src)
	if err := os.Remove(filepath.Join(dir, "dashboard.sql")); err != nil {
		t.Fatal(err)
	}
	sync()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("stale group survived", err)
	}
	write("dashboard.sql", src)
	write("queries_gen.go", []byte("package reporting\n"))
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "does not own") {
		t.Fatal("expected ownership guard", err)
	}
}

// TestSQLTimeInput keeps nullable cutoffs typed without changing the scan type of aggregates.
func TestSQLTimeInput(t *testing.T) {
	var col sqlColumn
	col.Name = "cutoff"
	col.Type.Name = "DATETIME"
	stmt := sqlStatement{Name: "Remove", Text: "DELETE FROM reviews WHERE created_at < ?", Cmd: ":exec"}
	stmt.Params = []sqlParam{{Number: 1, Column: col}}
	var methods sqlMethods
	if err := stmt.render(&methods, model{Name: "Reviews"}, "reviews.sql", "sqlite", nil); err != nil {
		t.Fatal(err)
	}
	if methods.imports["time"] != "time" || !strings.Contains(methods.String(), "cutoff *time.Time") {
		t.Fatal(methods.String())
	}
	if _, err := col.scalar(); err == nil {
		t.Fatal("timestamp result requires an explicit cast")
	}
	col.Array = true
	if col.timeInput() {
		t.Fatal("array treated as a scalar timestamp")
	}
	col.Type.Name = "DATE"
	if col.dateInput() {
		t.Fatal("array treated as a calendar date")
	}
	col.Array, col.Slice = false, true
	if col.dateInput() {
		t.Fatal("slice treated as a calendar date")
	}
}

// TestSQLScalarSize keeps sized columns equivalent to their unsized counterparts.
func TestSQLScalarSize(t *testing.T) {
	for name, want := range map[string]string{
		"VARCHAR(80)": "*string", "CHAR ( 8 )": "*string", "decimal(12, 2)": "*string",
		"pg_catalog.numeric(8,3)": "*string", "VARBINARY(16)": "*[]byte",
		"varchar(bad)": "", "int(8) custom": "", "unknown(8)": "", "timestamp(3)": "",
	} {
		var c sqlColumn
		c.Type.Name = name
		got, err := c.scalar()
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%s: got %q, %v, want %q", name, got, err, want)
		}
	}
	var cutoff sqlColumn
	cutoff.Type.Name = "timestamp(3)"
	if !cutoff.timeInput() {
		t.Fatal("sized timestamp lost its input type")
	}
}

// TestSQLExistingImports keeps generated signatures consistent with the model
// file when a field type has already introduced an import.
func TestSQLExistingImports(t *testing.T) {
	app := &ast.File{Name: ast.NewIdent("models")}
	for _, alias := range []string{"_", "."} {
		out := sqlMethods{app: app}
		if err := out.modelImports([]byte("package models\nimport " + alias + " \"time\"")); err != nil {
			t.Fatal(err)
		}
		if name := out.usePackage("time"); name != "time" || out.extraImports.String() != "import \"time\"\n" {
			t.Fatalf("invalid package qualifier %q after import %s", name, alias)
		}
	}
	out := sqlMethods{app: app}
	if err := out.modelImports([]byte("not a package")); err == nil {
		t.Fatal("expected malformed input to fail before adding methods")
	}
	if err := out.modelImports([]byte("package models\nimport clock \"time\"")); err != nil {
		t.Fatal(err)
	}
	if name := out.usePackage("time"); name != "clock" || out.extraImports.Len() != 0 {
		t.Fatalf("redeclared existing import as %q", name)
	}
	for range 2 {
		out.usePackage("context")
	}
	if s := out.extraImports.String(); s != "import \"context\"\n" {
		t.Fatal(s)
	}
}

// TestNativeTimeImport keeps schema ownership and model names intact while
// giving timestamp selectors a qualifier the application has not taken.
func TestNativeTimeImport(t *testing.T) {
	app, err := parser.ParseFile(token.NewFileSet(), "model.go", `package models
import _time "time"
var time = _time.Now()`, 0)
	if err != nil {
		t.Fatal(err)
	}
	src := []byte(syncHeader + `package models
import "time"
// Review keeps time.Time in this comment.
type Review struct { Time time.Time }
const column = "time.Time"
`)
	got, err := nativeTimeImport(app, src)
	if err != nil || !bytes.HasPrefix(got, []byte(syncHeader)) {
		t.Fatalf("lost schema sync header: %s, %v", got, err)
	}
	for _, want := range []string{`__time "time"`, "Time __time.Time", "// Review keeps time.Time in this comment.", `"time.Time"`} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
	again, err := nativeTimeImport(app, got)
	if err != nil || !bytes.Equal(again, got) {
		t.Fatal("renamed an existing import", err)
	}
	if _, err := nativeTimeImport(app, []byte(`import "time"`)); err == nil {
		t.Fatal("accepted malformed bindings")
	}
}

// TestSQLStoredImports covers two model files sharing a type under different
// aliases and a generated method that already uses a package's preferred name.
func TestSQLStoredImports(t *testing.T) {
	var out sqlMethods
	for _, typ := range []string{"time.Time", "*time.Time"} {
		if got, err := out.storedType(field{Type: typ}); err != nil || got != typ {
			t.Fatal(got, err)
		}
	}
	if out.extraImports.String() != "import \"time\"\n" {
		t.Fatal(out.extraImports.String())
	}
	app, err := parser.ParseFile(token.NewFileSet(), "model.go", "package models\nvar time = 0", 0)
	if err != nil {
		t.Fatal(err)
	}
	aliased := sqlMethods{app: app}
	if got, err := aliased.storedType(field{Type: "*time.Time"}); err != nil || got != "*_time.Time" {
		t.Fatal(got, err)
	}
	f := field{Type: "map[string][]time.Value", Imports: map[string]scalarPackage{
		"time": {path: "example.org/time"},
	}}
	if got, err := out.storedType(f); err != nil || got != "map[string][]_time.Value" {
		t.Fatal(got, err)
	}
	f.Type = "*clock.Value"
	f.Imports = map[string]scalarPackage{"clock": {path: "example.org/time", explicit: true}}
	if got, err := out.storedType(f); err != nil || got != "*_time.Value" {
		t.Fatal(got, err)
	}
	if strings.Count(out.extraImports.String(), "example.org/time") != 1 {
		t.Fatal(out.extraImports.String())
	}
	f.Type = "clock."
	if _, err := out.storedType(f); err == nil {
		t.Fatal("malformed stored type accepted")
	}
}

// TestSQLColumnOrderHint checks the suggested SQL itself, including a reserved column name.
func TestSQLColumnOrderHint(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const schema = `CREATE TABLE people ("from" TEXT NOT NULL, id INTEGER PRIMARY KEY);`
	if _, err := pool.Exec(schema + `INSERT INTO people VALUES ('Rome', 1)`); err != nil {
		t.Fatal(err)
	}
	m := model{Name: "Person", SQL: "people", Fields: []field{
		{Name: "ID", SQL: "id", Kind: "scalar", Type: "int64"},
		{Name: "From", SQL: "from", Kind: "scalar", Type: "string"},
	}}
	for _, query := range []string{
		`SELECT * FROM people`,
		`WITH ids AS (SELECT id FROM people) SELECT p.* FROM people p JOIN ids ON p.id=ids.id`,
		`UPDATE people SET "from"='Rome' RETURNING *`,
	} {
		stmts, err := analyzeSQL("sqlite", schema, "people.sql", []byte("-- name: Browse :many\n"+query+";"))
		if err != nil {
			t.Fatal(err)
		}
		var warnings strings.Builder
		err = stmts[0].render(&sqlMethods{warnings: &warnings}, m, "people.sql", "sqlite", []model{m})
		hint := warnings.String()
		if err != nil {
			hint = err.Error()
		}
		_, columns, ok := strings.Cut(strings.TrimSpace(hint), "order: ")
		if !ok {
			t.Fatalf("no column order for %s: %s", query, hint)
		}
		fixed := strings.Replace(strings.Replace(query, "p.*", "*", 1), "*", columns, 1)
		var id int64
		var from string
		if err := pool.QueryRow(fixed).Scan(&id, &from); err != nil || id != 1 || from != "Rome" {
			t.Fatalf("suggested %s returned %d, %s, %v", fixed, id, from, err)
		}
	}
}

// TestSQLEagerColumnOrder preserves established projection types while giving
// WITH and RETURNING callers the same column guidance as deferred reads.
func TestSQLEagerColumnOrder(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec("CREATE TABLE people (name TEXT NOT NULL, id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	db := &catalog{dialect: "sqlite", query: pool.Query}
	m := model{Name: "Person", SQL: "people", Fields: []field{
		{Name: "Name", SQL: "name", Kind: "scalar", Type: "string"},
		{Name: "ID", SQL: "id", Kind: "scalar", Type: "int64"},
	}}
	for _, tc := range []struct{ sql, result, suggestion string }{
		{"WITH ids AS (SELECT id FROM people) SELECT p.* FROM people p JOIN ids ON ids.id=p.id", "PersonBrowse", `p."id", p."name"`},
		{"UPDATE people SET name='Ann' WHERE id=1 RETURNING *", "PersonBrowse", `"id", "name"`},
		{"UPDATE people SET name='Ann' WHERE id=1 RETURNING id,name", "Person", ""},
		{"WITH ids AS (SELECT id FROM people) SELECT p.id,p.name FROM people p JOIN ids ON ids.id=p.id", "Person", ""},
		{"UPDATE people SET name='Ann' WHERE id=1 RETURNING name", "PersonBrowse", ""},
	} {
		dir := t.TempDir()
		data := []byte("-- name: Browse :many\n" + tc.sql + ";")
		if err := os.WriteFile(filepath.Join(dir, "people.sql"), data, 0600); err != nil {
			t.Fatal(err)
		}
		var warnings strings.Builder
		out, err := addNamedSQL(db, dir, &ast.File{Name: ast.NewIdent("models")}, []model{m}, nil, &warnings)
		if err != nil || !bytes.Contains(out, []byte("Browse(ctx context.Context) ([]"+tc.result+", error)")) {
			t.Fatalf("%s: %v, %s", tc.sql, err, out)
		}
		want := ""
		if tc.suggestion != "" {
			want = "people.sql: Browse returns the PersonBrowse projection. To return Person, use this column order: " + tc.suggestion + "\n"
		}
		if got := warnings.String(); got != want {
			t.Errorf("%s: got warning %q, want %q", tc.sql, got, want)
		}
	}
}
