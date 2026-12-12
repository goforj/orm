package main

import (
	"fmt"
	"go/ast"
	"io"
	"slices"
	"strconv"
	"strings"
)

// warnModelHooks reports GORM lifecycle methods before a model is migrated to scalar mappings.
func warnModelHooks(out io.Writer, p *packageSource) {
	methods := map[string][]string{}
	embeds := map[string][]string{}
	for _, decl := range p.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil || !p.gormHook(d) {
				continue
			}
			owner := localName(d.Recv.List[0].Type)
			methods[owner] = append(methods[owner], d.Name.Name)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				typ, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				st, ok := typ.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range st.Fields.List {
					if len(field.Names) == 0 && field.Type.Pos().IsValid() {
						embeds[typ.Name.Name] = append(embeds[typ.Name.Name], localName(field.Type))
					}
				}
			}
		}
	}
	if len(methods) == 0 {
		return
	}
	for _, mapping := range p.names {
		name, _, _ := strings.Cut(mapping, "=")
		pending := []string{name}
		seen := map[string]bool{}
		var hooks []string
		for len(pending) > 0 {
			current := pending[0]
			pending = pending[1:]
			if current == "" || seen[current] {
				continue
			}
			seen[current] = true
			hooks = append(hooks, methods[current]...)
			pending = append(pending, embeds[current]...)
		}
		if len(hooks) > 0 {
			slices.Sort(hooks)
			fmt.Fprintf(out, "ormgen: %s.%s declares or embeds GORM hooks (%s). GoForj scalar reads and writes bypass model methods. Keep hook-dependent operations on GORM structs.\n", p.name, name, strings.Join(slices.Compact(hooks), ", "))
		}
	}
}

// localName recognizes local pointer and value receivers without loading user code.
func localName(expr ast.Expr) string {
	if ptr, ok := expr.(*ast.StarExpr); ok {
		expr = ptr.X
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// gormHook checks the signature and the import in the method's own file.
func (p *packageSource) gormHook(fn *ast.FuncDecl) bool {
	switch fn.Name.Name {
	case "BeforeSave", "AfterSave", "BeforeCreate", "AfterCreate", "BeforeUpdate", "AfterUpdate", "BeforeDelete", "AfterDelete", "AfterFind":
	default:
		return false
	}
	if fn.Type.Params.NumFields() != 1 || fn.Type.Results.NumFields() != 1 {
		return false
	}
	result, ok := fn.Type.Results.List[0].Type.(*ast.Ident)
	if !ok || result.Name != "error" {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := ptr.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "DB" {
		return false
	}
	for _, imp := range p.file.Imports {
		if p.fset.File(imp.Pos()) != p.fset.File(fn.Pos()) {
			continue
		}
		path, _ := strconv.Unquote(imp.Path.Value)
		if path != gormImport {
			continue
		}
		alias := "gorm"
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		return localName(sel.X) == alias
	}
	return false
}
