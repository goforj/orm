package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// updateShape associates an app-owned struct with writable columns on one model.
type updateShape struct {
	Writer   string
	Name     string
	Fields   []updateField
	Optional []updateShape
}

// updateField keeps the full selector so a promoted field cannot be shadowed by a group name.
type updateField struct {
	field
	Selector string
}

// updateParser checks a single update across its embedded declarations.
type updateParser struct {
	fset         *token.FileSet
	file         *ast.File
	structs      map[string]*ast.TypeSpec
	owner        *model
	method       string
	active, seen map[string]bool
}

// discoverUpdates binds ModelPurposeUpdate structs after sync has resolved all model column overrides.
func discoverUpdates(fset *token.FileSet, file *ast.File, models []model, method string) error {
	structs := map[string]*ast.TypeSpec{}
	existing := map[string]bool{}
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == method {
			receiver := fn.Recv.List[0].Type
			if ptr, ok := receiver.(*ast.StarExpr); ok {
				receiver = ptr.X
			}
			if id, ok := receiver.(*ast.Ident); ok {
				existing[id.Name] = true
			}
		}
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, spec := range g.Specs {
			ts := spec.(*ast.TypeSpec)
			if _, ok := ts.Type.(*ast.StructType); ok {
				structs[ts.Name.Name] = ts
			}
		}
	}
	// The package can already own the preferred private helper name.
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && strings.HasPrefix(id.Name, "ormColumns") {
			used[id.Name] = true
		}
		return true
	})
	for _, name := range sortedUpdateNames(structs) {
		var owner *model
		for i := range models {
			m := &models[i]
			rest, ok := strings.CutPrefix(name, m.Name)
			initial, _ := utf8.DecodeRuneInString(rest)
			if ok && unicode.IsUpper(initial) && (owner == nil || len(m.Name) > len(owner.Name)) {
				owner = m
			}
			if name == m.Name {
				owner = nil
				break
			}
		}
		if owner == nil {
			continue
		}
		if existing[name] {
			return fmt.Errorf("%s.%s already exists", name, method)
		}
		writer := "ormColumns" + name
		for used[writer] {
			writer += "_"
		}
		shape := updateShape{Name: name, Writer: writer}
		parser := updateParser{fset: fset, file: file, structs: structs, owner: owner, method: method, active: map[string]bool{}, seen: map[string]bool{}}
		if err := parser.collect(&shape, name, ""); err != nil {
			return fmt.Errorf("%s: %s: %w", fset.Position(structs[name].Pos()), name, err)
		}
		if len(shape.Fields) == 0 && len(shape.Optional) == 0 {
			return fmt.Errorf("%s has no writable fields", name)
		}
		owner.Updates = append(owner.Updates, shape)
	}
	return nil
}

// sortedUpdateNames makes file generation reproducible across Go map iteration orders.
func sortedUpdateNames(structs map[string]*ast.TypeSpec) []string {
	var names []string
	for name := range structs {
		if strings.HasSuffix(name, "Update") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// writableField mirrors the runtime's update guard while sync still has the model declaration.
func (m *model) writableField(col field) bool {
	if col.Kind != "scalar" || col.Mapper == "SoftDeleteField" || col.Mapper == "GeneratedField" {
		return false
	}
	if len(m.KeyParts) == 0 {
		return col.SQL != m.KeySQL
	}
	return !slices.ContainsFunc(m.KeyParts, func(part field) bool { return part.SQL == col.SQL })
}

// collect flattens value embeddings and keeps each pointer group conditional.
func (p *updateParser) collect(out *updateShape, name, prefix string) error {
	ts := p.structs[name]
	if ts == nil || ts.Assign.IsValid() || ts.TypeParams != nil {
		return fmt.Errorf("%s must be a local, non-generic struct definition", name)
	}
	if p.active[name] {
		return fmt.Errorf("recursive update embedding %s", name)
	}
	p.active[name] = true
	defer delete(p.active, name)
	for _, f := range ts.Type.(*ast.StructType).Fields.List {
		if len(f.Names) == 0 {
			if err := p.embed(out, f.Type, name, prefix); err != nil {
				return err
			}
			continue
		}
		var typ bytes.Buffer
		if err := format.Node(&typ, p.fset, f.Type); err != nil {
			return err
		}
		spelling := timestampField(p.fset, p.file, f.Type, nil, false)
		if spelling == "" {
			spelling = typ.String()
			if strings.TrimPrefix(spelling, "*") == "time.Time" {
				return fmt.Errorf("%s must use the standard time package", name)
			}
		}
		for _, id := range f.Names {
			if id.Name == p.method {
				return fmt.Errorf("%s conflicts with generated method %s", name, p.method)
			}
			col, ok := p.owner.fieldNamed(id.Name)
			if !ok || !p.owner.writableField(col) {
				return fmt.Errorf("%s is not a writable field of %s", id.Name, p.owner.Name)
			}
			if spelling != col.Type {
				return fmt.Errorf("%s.%s requires %s, got %s", p.owner.Name, id.Name, col.Type, spelling)
			}
			if p.seen[col.Name] {
				return fmt.Errorf("ambiguous update field %s", col.Name)
			}
			p.seen[col.Name] = true
			out.Fields = append(out.Fields, updateField{field: col, Selector: prefix + col.Name})
		}
	}
	return nil
}

// embed keeps a selector relative to its nearest guarded parent so nested nil pointers are never read.
func (p *updateParser) embed(out *updateShape, typ ast.Expr, name, prefix string) error {
	ptr, optional := typ.(*ast.StarExpr)
	if optional {
		typ = ptr.X
	}
	id, ok := typ.(*ast.Ident)
	if !ok {
		return fmt.Errorf("%s must embed a local struct or pointer to one", name)
	}
	if id.Name == p.method {
		return fmt.Errorf("%s conflicts with generated method %s", name, p.method)
	}
	selector := prefix + id.Name
	if !optional {
		return p.collect(out, id.Name, selector+".")
	}
	group := updateShape{Name: selector}
	if err := p.collect(&group, id.Name, ""); err != nil {
		return err
	}
	if len(group.Fields) == 0 && len(group.Optional) == 0 {
		return fmt.Errorf("%s has no writable fields", id.Name)
	}
	out.Optional = append(out.Optional, group)
	return nil
}
