package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// nativeTimeImport keeps typed columns and SQL methods on the same import.
// The native renderer normalizes even an application alias like clock.Time
// to time.Time. Rename that qualifier before the SQL methods reuse it.
func nativeTimeImport(app *ast.File, source []byte) ([]byte, error) {
	if !bytes.Contains(source, []byte(`"time"`)) || !packageNameUsed(app, "time") {
		return source, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "queries_gen.go", source, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	for _, spec := range file.Imports {
		if spec.Name != nil || spec.Path.Value != `"time"` {
			continue
		}
		name := sqlPrivateName(app, "time", "")
		spec.Name = ast.NewIdent(name)
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Time" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" {
					id.Name = name
				}
			}
			return true
		})
		var buf bytes.Buffer
		if err := format.Node(&buf, fset, file); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return source, nil
}

// sqlPrivateName keeps generated helpers out of the application's namespace.
func sqlPrivateName(app *ast.File, name, ownPath string) string {
	if app == nil {
		return name
	}
	for packageNameUsed(app, name) || slices.ContainsFunc(app.Imports, func(spec *ast.ImportSpec) bool {
		path, _ := strconv.Unquote(spec.Path.Value)
		return path != ownPath && importName(spec, path) == name
	}) {
		name = "_" + name
	}
	return name
}

// modelImports reuses any names the model bindings already chose for field
// types. The runtime import is shared by the entire generated file.
func (out *sqlMethods) modelImports(source []byte) error {
	if packageNameUsed(out.app, "orm") {
		return fmt.Errorf("queries_gen.go needs the import name orm. Rename the conflicting package declaration")
	}
	if len(source) == 0 {
		return nil
	}
	file, err := parser.ParseFile(token.NewFileSet(), "queries_gen.go", source, parser.ImportsOnly)
	if err != nil {
		return err
	}
	out.imports = make(map[string]string)
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if name := importName(imp, path); name != "_" && name != "." {
			out.imports[path] = name
		}
	}
	return nil
}

// usePackage reserves one of the standard library imports used by SQL methods.
func (out *sqlMethods) usePackage(name string) string {
	return out.useImport(name, scalarPackage{path: name})
}

// useImport shares imports across bindings, stored fields and generated
// methods, even if two model files use different aliases for the same type.
func (out *sqlMethods) useImport(preferred string, pkg scalarPackage) string {
	if name := out.imports[pkg.path]; name != "" {
		return name
	}
	if out.imports == nil {
		out.imports = make(map[string]string)
	}
	name := sqlPrivateName(out.app, preferred, pkg.path)
	for out.importTaken(name) {
		name = sqlPrivateName(out.app, "_"+name, pkg.path)
	}
	out.imports[pkg.path] = name
	if name == preferred && !pkg.explicit {
		fmt.Fprintf(&out.extraImports, "import %q\n", pkg.path)
	} else {
		fmt.Fprintf(&out.extraImports, "import %s %q\n", name, pkg.path)
	}
	return name
}

// importTaken includes aliases introduced by earlier generated SQL statements.
func (out *sqlMethods) importTaken(name string) bool {
	for _, used := range out.imports {
		if used == name {
			return true
		}
	}
	return false
}

// storedType imports the logical Go type of a serialized field only when a
// projection or a mutation actually names it. A full model needs no extra import.
func (out *sqlMethods) storedType(f field) (string, error) {
	if len(f.Imports) == 0 {
		// timestampField canonicalizes time aliases before collecting imports.
		if strings.TrimPrefix(f.Type, "*") == "time.Time" {
			return strings.Replace(f.Type, "time.", out.usePackage("time")+".", 1), nil
		}
		return f.Type, nil
	}
	expr, err := parser.ParseExpr(f.Type)
	if err != nil {
		return "", err
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return false
		}
		if pkg, ok := f.Imports[id.Name]; ok {
			id.Name = out.useImport(id.Name, pkg)
		}
		return false
	})
	var typ strings.Builder
	if err := format.Node(&typ, token.NewFileSet(), expr); err != nil {
		return "", err
	}
	return typ.String(), nil
}
