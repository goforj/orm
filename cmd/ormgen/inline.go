package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"strconv"
)

const queryBegin = "//orm:begin queries"
const queryEnd = "//orm:end queries"

// queryRegion recognizes only standalone Go comments outside handwritten declarations.
func queryRegion(file *ast.File, loc *token.File, src []byte) (modelSite, bool, error) {
	site := modelSite{path: loc.Name()}
	found := false
	for _, group := range file.Comments {
		for _, c := range group.List {
			if c.Text != queryBegin && c.Text != queryEnd {
				continue
			}
			pos := loc.Offset(c.Pos())
			if loc.Position(c.Pos()).Column != 1 {
				continue
			}
			for _, decl := range file.Decls {
				if decl.Pos() <= c.Pos() && c.Pos() < decl.End() {
					return site, false, fmt.Errorf("query marker inside a declaration in %s", site.path)
				}
			}
			if c.Text == queryBegin && !found {
				site.start = pos
				found = true
				continue
			}
			if c.Text != queryEnd || !found || site.end != 0 {
				return site, false, fmt.Errorf("invalid query markers in %s", site.path)
			}
			site.end = loc.Offset(c.End())
			if site.end < len(src) && src[site.end] == '\r' {
				site.end++
			}
			if site.end < len(src) && src[site.end] == '\n' {
				site.end++
			}
		}
	}
	if found && site.end == 0 {
		return site, false, fmt.Errorf("unclosed query block in %s", site.path)
	}
	return site, found, nil
}

const compatImport = "goforj.dev/orm/gorm"
const gormImport = "gorm.io/gorm"

// importName resolves the two runtimes that share the package name orm.
func importName(spec *ast.ImportSpec, pkg string) string {
	if spec.Name != nil {
		return spec.Name.Name
	}
	if pkg == compatImport {
		return "orm"
	}
	base := path.Base(pkg)
	if len(base) > 1 && base[0] == 'v' {
		if _, err := strconv.Atoi(base[1:]); err == nil {
			return path.Base(path.Dir(pkg))
		}
	}
	return base
}

// removeInlineQueries migrates only the declarations owned by the previous model-file generator.
func removeInlineQueries(filename string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	site, found, err := queryRegion(file, fset.File(file.Pos()), src)
	if err != nil {
		return nil, err
	}
	if !found {
		return src, nil
	}
	start := site.start
	if start >= 2 && src[start-2] == '\n' && src[start-1] == '\n' {
		start--
	}
	src = append(bytes.Clone(src[:start]), src[site.end:]...)
	file, err = parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	loc := fset.File(file.Pos())
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if x, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := x.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	// Work backwards so changing one import declaration preserves offsets for the others.
	for i := len(file.Decls) - 1; i >= 0; i-- {
		d, ok := file.Decls[i].(*ast.GenDecl)
		if !ok || d.Tok != token.IMPORT {
			continue
		}
		var kept []ast.Spec
		for _, spec := range d.Specs {
			imp := spec.(*ast.ImportSpec)
			p, _ := strconv.Unquote(imp.Path.Value)
			name := importName(imp, p)
			if (p == compatImport || p == ormImport || p == gormImport) && name != "_" && name != "." && !used[name] {
				continue
			}
			kept = append(kept, spec)
		}
		if len(kept) == len(d.Specs) {
			continue
		}
		var out bytes.Buffer
		a, b := loc.Offset(d.Pos()), loc.Offset(d.End())
		d.Specs = kept
		if len(kept) > 0 {
			if err := format.Node(&out, fset, d); err != nil {
				return nil, err
			}
		}
		if len(kept) == 0 {
			for b < len(src) && (src[b] == '\n' || src[b] == '\r') {
				b++
			}
		}
		src = bytes.Join([][]byte{src[:a], out.Bytes(), src[b:]}, nil)
	}
	return src, nil
}
