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
	Name   string
	Fields []field
}

// discoverUpdates binds ModelPurposeUpdate structs after sync has resolved all model column overrides.
func discoverUpdates(fset *token.FileSet, file *ast.File, models []model) error {
	structs := map[string]*ast.TypeSpec{}
	existing := map[string]bool{}
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "ORMColumns" {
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
			return fmt.Errorf("%s.ORMColumns already exists", name)
		}
		fields, err := updateFields(fset, file, structs, owner, name, map[string]bool{})
		if err != nil {
			return fmt.Errorf("%s: %s: %w", fset.Position(structs[name].Pos()), name, err)
		}
		if len(fields) == 0 {
			return fmt.Errorf("%s has no writable fields", name)
		}
		owner.Updates = append(owner.Updates, updateShape{name, fields})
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

// updateFields flattens value embeddings and verifies their leaves against the mapped model.
func updateFields(fset *token.FileSet, file *ast.File, structs map[string]*ast.TypeSpec, m *model, name string, active map[string]bool) ([]field, error) {
	ts := structs[name]
	if ts == nil || ts.Assign.IsValid() || ts.TypeParams != nil {
		return nil, fmt.Errorf("%s must be a local, non-generic struct definition", name)
	}
	if active[name] {
		return nil, fmt.Errorf("recursive update embedding %s", name)
	}
	active[name] = true
	defer delete(active, name)
	var out []field
	seen := map[string]bool{}
	for _, f := range ts.Type.(*ast.StructType).Fields.List {
		var fields []field
		if len(f.Names) == 0 {
			id, ok := f.Type.(*ast.Ident)
			if !ok {
				return nil, fmt.Errorf("%s must embed local structs by value", name)
			}
			var err error
			fields, err = updateFields(fset, file, structs, m, id.Name, active)
			if err != nil {
				return nil, err
			}
		} else {
			var typ bytes.Buffer
			if err := format.Node(&typ, fset, f.Type); err != nil {
				return nil, err
			}
			spelling := timestampField(fset, file, f.Type)
			if spelling == "" {
				spelling = typ.String()
				if strings.TrimPrefix(spelling, "*") == "time.Time" {
					return nil, fmt.Errorf("%s must use the standard time package", name)
				}
			}
			for _, id := range f.Names {
				if id.Name == "ORMColumns" {
					return nil, fmt.Errorf("%s conflicts with generated method ORMColumns", name)
				}
				col, ok := m.fieldNamed(id.Name)
				if !ok || !m.writableField(col) {
					return nil, fmt.Errorf("%s is not a writable field of %s", id.Name, m.Name)
				}
				if spelling != col.Type {
					return nil, fmt.Errorf("%s.%s requires %s, got %s", m.Name, id.Name, col.Type, spelling)
				}
				fields = append(fields, col)
			}
		}
		for _, col := range fields {
			if seen[col.Name] {
				return nil, fmt.Errorf("ambiguous update field %s", col.Name)
			}
			seen[col.Name] = true
			out = append(out, col)
		}
	}
	return out, nil
}
