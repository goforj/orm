package contract

import (
	"go/ast"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestPackageFunctions requires an explicit reason when an operation has no receiver.
func TestPackageFunctions(t *testing.T) {
	classes := []string{
		// Session construction and generated bindings.
		"Open Bind AppendOnly Keyless BindColumn BindTextColumn BindPointerColumn BindNullableColumn BindNumberColumn BindNullableNumberColumn BindNullableTextColumn BindFloatColumn BindNullableFloatColumn Chain Logging NewLogger NewConsoleLogger Replicas MySQLBatchConnector",
		// Changes accepts a runtime slice of heterogeneous assignments.
		"Changes",
		// Released functions retained for existing callers and generated models.
		"IsTrue IsFalse EqBoolLiteral",
		"InsertRelated ProjectWith Aggregate Value DistinctValues Related Through WhereSubquery Join JoinAs RelatedAggregate Project Pluck Membership",
	}
	want := strings.Fields(strings.Join(classes, " "))
	var got []string
	paths, err := filepath.Glob(root + "/*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		_, file := parse(t, path)
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.IsExported() {
				got = append(got, fn.Name.Name)
			}
		}
	}
	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("review orm.%s against DESIGN.md before adding a package function", name)
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("stale function approval for orm.%s", name)
		}
	}
}

// reviewed records exceptions by exact recipe so they cannot spread to other examples.
var reviewed = map[string]string{
	"open":       "Open",
	"appendonly": "AppendOnly", "cleanup": "Keyless", "route": "Open Replicas",
}

// reviewCalls looks through explicit type arguments and distinguishes data values from mapped names.
func reviewCalls(body string) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "recipe.go", "package example\nfunc example(){\n"+body+"\n}", 0)
	if err != nil {
		return nil, err
	}
	var calls []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		op := ast.Unparen(call.Fun)
		switch expr := op.(type) {
		case *ast.IndexExpr:
			op = expr.X
		case *ast.IndexListExpr:
			op = expr.X
		}
		selector, ok := op.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := selector.Sel.Name
		if id, ok := selector.X.(*ast.Ident); ok && id.Name == "orm" {
			calls = append(calls, name)
			return true
		}
		switch name {
		case "Where", "WhereColumn", "WhereIn", "WhereNotIn", "WhereNull", "WhereNotNull", "UpsertMany":
			calls = append(calls, name)
		case "OrderBy", "OrderByDesc", "Count", "Exists", "FindOrCreate", "InsertOrIgnore", "InsertReturning", "InsertWithDefaults", "CompareAndSwap", "Min", "Max", "Sum", "Avg":
			for _, arg := range call.Args {
				if literal, ok := arg.(*ast.BasicLit); ok && literal.Kind == token.STRING {
					calls = append(calls, name+":string")
					break
				}
			}
		}
		return true
	})
	return calls, nil
}

// TestCookbookDX enforces the call sites in the README and query guides, including approved exceptions.
func TestCookbookDX(t *testing.T) {
	seen := map[string]bool{}
	for _, path := range []string{
		root + "/integration/cookbook_test.go",
		root + "/integration/examples/quickstart/main.go",
		root + "/integration/named_sql_example_test.go",
		root + "/integration/ormtest_test.go",
		root + "/benchmarks/models/examples_test.go",
	} {
		_, file := parse(t, path)
		for _, imp := range file.Imports {
			if imp.Path.Value == `"goforj.dev/orm"` && imp.Name != nil {
				t.Fatal("use the canonical orm import in the cookbook")
			}
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		for _, part := range strings.Split(string(source), "// readme:begin ")[1:] {
			name, rest, _ := strings.Cut(part, "\n")
			body, _, ok := strings.Cut(rest, "// readme:end "+name+"\n")
			if !ok || seen[name] {
				t.Fatalf("malformed recipe %s", name)
			}
			seen[name] = true
			got, err := reviewCalls(body)
			want := strings.Fields(reviewed[name])
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("%s needs DX review: saw %v, approved %v, parse error %v", name, got, want, err)
			}
		}
	}
	for name := range reviewed {
		if !seen[name] {
			t.Errorf("stale recipe approval %s", name)
		}
	}
}

// TestReviewCalls protects literal data and catches both ordinary and generic package helpers.
func TestReviewCalls(t *testing.T) {
	for code, want := range map[string]string{
		`q.Filter(m.Enabled.Eq(enabled))`:                 "",
		`q.Filter(orm.EqBoolLiteral(m.Enabled, enabled))`: "EqBoolLiteral",
		`q.Filter(m.Name.NotLike("internal-%"))`:          "",
		`q.Filter(orm.NotLike(m.Name, "internal-%"))`:     "NotLike",
		`orm.Pluck[string](ctx, q, "name")`:               "Pluck",
		`orm.JoinAs[A,B](ctx, q, "id", c, "id")`:          "JoinAs",
		`q.Report(&r).OrderByDesc(&r.Total)`:              "",
		`q.OrderByDesc("id")`:                             "OrderByDesc:string",
		`q.Where(predicate, true)`:                        "Where",
		`q.InsertOrIgnore(ctx, rows, "name")`:             "InsertOrIgnore:string",
	} {
		got, err := reviewCalls(code)
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, error %v", code, got, err)
		}
	}
	if _, err := reviewCalls("q.("); err == nil {
		t.Fatal("malformed example accepted")
	}
}

// TestQuerySurface includes promoted generic methods, which reflect.Type.NumMethod omits.
func TestQuerySurface(t *testing.T) {
	const path = "goforj.dev/orm/dashboard"
	data, err := exec.Command("go", "list", "-deps", "-export", "-f", "{{.ImportPath}}={{.Export}}", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	archives := map[string]string{}
	for line := range strings.Lines(string(data)) {
		name, archive, _ := strings.Cut(strings.TrimSpace(line), "=")
		archives[name] = archive
	}
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(name string) (io.ReadCloser, error) { return os.Open(archives[name]) })
	pkg, err := imp.Import(path)
	if err != nil {
		t.Fatal(err)
	}
	methods := types.NewMethodSet(pkg.Scope().Lookup("MonitorQuery").Type())
	checkSQLNames(t, methods)
	var exported, private []string
	for i := range methods.Len() {
		if method := methods.At(i).Obj(); method.Exported() {
			exported = append(exported, method.Name())
		} else {
			private = append(private, method.Name())
		}
	}
	// Each promoted method can generate wrappers for every model and its importers.
	if len(private) > 6 {
		t.Errorf("review promoted private methods against the dashboard compile benchmark: %v", private)
	}
	guide, err := os.ReadFile(root + "/docs/query-methods.md")
	if err != nil {
		t.Fatal(err)
	}
	var documented []string
	for line := range strings.Lines(string(guide)) {
		if strings.HasPrefix(line, "| `") {
			cell, _, _ := strings.Cut(line[2:], " |")
			for _, method := range strings.Split(cell, ", ") {
				documented = append(documented, strings.Trim(method, "`"))
			}
		}
	}
	slices.Sort(documented)
	slices.Sort(exported)
	if len(exported) > 69 || !slices.Equal(documented, exported) {
		t.Fatalf("review MonitorQuery's %d methods against docs/query-methods.md\nexported: %v\ndocumented: %v", len(exported), exported, documented)
	}
}

// checkSQLNames prevents a new builder method from being shadowed by a named
// statement. Relationship methods belong to each model and are checked separately.
func checkSQLNames(t *testing.T, methods *types.MethodSet) {
	t.Helper()
	want := []string{"Bound", "Query"}
	for i := range methods.Len() {
		method := methods.At(i)
		if len(method.Index()) > 1 && method.Obj().Exported() {
			want = append(want, method.Obj().Name())
		}
	}
	slices.Sort(want)
	_, file := parse(t, root+"/cmd/ormgen/sql_render.go")
	for node := range ast.Preorder(file) {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "reservedSQLNames" {
			continue
		}
		if len(spec.Values) != 1 {
			t.Fatal("expected one reservedSQLNames value")
		}
		literal, ok := spec.Values[0].(*ast.BasicLit)
		if !ok {
			t.Fatal("reservedSQLNames must list the model query names")
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Fields(value)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("update reservedSQLNames for generated model queries\ngot: %v\nwant: %v", got, want)
		}
		return
	}
	t.Fatal("missing reservedSQLNames in ormgen")
}

// TestGeneratedBudget keeps per-field methods out of representative applications.
func TestGeneratedBudget(t *testing.T) {
	for _, fixture := range []struct {
		path           string
		methods, lines int
		tables         int
	}{
		{"dashboard/queries_gen.go", 20, 278, 2},
		{"integration/catalog/queries_gen.go", 19, 374, 5},
		{"integration/examples/models/queries_gen.go", 10, 158, 1},
	} {
		fs, file := parse(t, filepath.Join(root, fixture.path))
		methods, tables := 0, 0
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn.Recv != nil {
				methods++
			} else if fn.Name.IsExported() {
				tables++
			}
		}
		// Each plural function reuses the model's existing column type.
		if tables != fixture.tables {
			t.Errorf("%s has %d selector bindings, want %d", fixture.path, tables, fixture.tables)
		}
		if lines := fs.File(file.Pos()).LineCount(); methods > fixture.methods || lines > fixture.lines+5*fixture.tables {
			t.Errorf("%s grew to %d methods and %d lines, review generator output", fixture.path, methods, lines)
		}
	}
}

// TestSelectorMethods keeps package selectors and local columns in sync, including generic methods.
func TestSelectorMethods(t *testing.T) {
	methods := map[string]map[string]string{}
	paths, err := filepath.Glob(root + "/*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fs, file := parse(t, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() {
				continue
			}
			recv, ok := fn.Recv.List[0].Type.(*ast.IndexListExpr)
			if !ok {
				continue
			}
			name := recv.X.(*ast.Ident).Name
			if !strings.HasSuffix(name, "Column") && !strings.HasSuffix(name, "Field") {
				continue
			}
			if methods[name] == nil {
				methods[name] = make(map[string]string)
			}
			var signature strings.Builder
			if err := format.Node(&signature, fs, fn.Type); err != nil {
				t.Fatal(err)
			}
			methods[name][fn.Name.Name] = signature.String()
		}
	}
	for _, prefix := range []string{"", "Pointer", "Text", "Nullable", "NullableText", "Number", "NullableNumber", "Float", "NullableFloat"} {
		columns, selectors := methods[prefix+"Column"], methods[prefix+"Field"]
		if len(columns) == 0 || !maps.Equal(columns, selectors) {
			t.Errorf("%sField methods %v differ from %sColumn methods %v", prefix, selectors, prefix, columns)
		}
	}
}
