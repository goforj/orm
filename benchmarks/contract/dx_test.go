package contract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPackageFunctions requires an explicit reason when an operation has no receiver.
func TestPackageFunctions(t *testing.T) {
	classes := []string{
		// Session construction and generated bindings.
		"Open Bind AppendOnly Keyless BindColumn BindTextColumn BindNullableColumn Chain Logging Replicas MySQLBatchConnector",
		// Operations spanning models or introducing a new result type.
		"InnerJoinAs LeftJoinAs GroupBy ProjectWith InsertRelated",
		// Ordinary Go struct fields cannot implement methods. Changes accepts a dynamic slice.
		"Eq Ne Gt Gte Lt Lte Asc Desc As Changes",
		// Released functions retained for existing callers and generated models.
		"Aggregate Value DistinctValues Related Through WhereSubquery Join JoinAs RelatedAggregate Project Pluck Membership",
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
	"inner": "InnerJoinAs", "left": "LeftJoinAs",
	"project": "ProjectWith", "alias": "ProjectWith",
	"nullagg": "GroupBy", "averages": "GroupBy",
	"parent": "ProjectWith Count:string", "presence": "ProjectWith Exists:string",
	"summary":    "GroupBy Gte Desc Asc",
	"relatedagg": "RelatedAggregate",
	"child":      "InsertRelated", "profile": "InsertRelated",
	"appendonly": "AppendOnly", "cleanup": "Keyless", "route": "Open Replicas",
	"cas": "CompareAndSwap:string", "defaults": "InsertReturning:string",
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
		case "Where", "OrderBy", "OrderByDesc", "WhereColumn", "WhereIn", "WhereNotIn", "WhereNull", "WhereNotNull", "UpsertMany":
			calls = append(calls, name)
		case "Count", "Exists", "FindOrCreate", "InsertOrIgnore", "InsertReturning", "InsertWithDefaults", "CompareAndSwap", "Min", "Max", "Sum", "Avg":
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

// TestCookbookDX enforces the call sites shipped in the README, including unchanged exceptions.
func TestCookbookDX(t *testing.T) {
	const path = root + "/integration/cookbook_test.go"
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
	seen := map[string]bool{}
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
	for name := range reviewed {
		if !seen[name] {
			t.Errorf("stale recipe approval %s", name)
		}
	}
}

// TestReviewCalls protects literal data and catches both ordinary and generic package helpers.
func TestReviewCalls(t *testing.T) {
	for code, want := range map[string]string{
		`q.Filter(m.Name.NotLike("internal-%"))`:      "",
		`q.Filter(orm.NotLike(m.Name, "internal-%"))`: "NotLike",
		`orm.Pluck[string](ctx, q, "name")`:           "Pluck",
		`orm.JoinAs[A,B](ctx, q, "id", c, "id")`:      "JoinAs",
		`q.Where(predicate, true)`:                    "Where",
		`q.InsertOrIgnore(ctx, rows, "name")`:         "InsertOrIgnore:string",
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

// TestGeneratedBudget keeps per-field methods out of both representative applications.
func TestGeneratedBudget(t *testing.T) {
	for _, fixture := range []struct {
		path           string
		methods, lines int
	}{
		{"dashboard/queries_gen.go", 20, 287},
		{"integration/catalog/queries_gen.go", 15, 272},
	} {
		fs, file := parse(t, filepath.Join(root, fixture.path))
		methods := 0
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil {
				methods++
			}
		}
		if lines := fs.File(file.Pos()).LineCount(); methods > fixture.methods || lines > fixture.lines {
			t.Errorf("%s grew to %d methods and %d lines, review generator output", fixture.path, methods, lines)
		}
	}
}
