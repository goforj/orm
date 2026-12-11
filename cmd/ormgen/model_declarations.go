package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"

	"github.com/jinzhu/inflection"
)

// modelDeclaration records a static relationship without executing application code.
type modelDeclaration struct {
	parent, child, key, name    string
	kindField, kindValue        string
	pivot, sourceKey, targetKey string
	one                         bool
	pos                         token.Position
}

// modelDeclarations reads the model hook in its own file so import aliases resolve correctly.
func modelDeclarations(fset *token.FileSet, file *ast.File) ([]modelDeclaration, error) {
	pkg := ""
	for _, spec := range file.Imports {
		path, _ := strconv.Unquote(spec.Path.Value)
		if path == ormImport {
			pkg = "orm"
			if spec.Name != nil {
				pkg = spec.Name.Name
			}
		}
	}
	if pkg == "" {
		return nil, nil
	}
	var out []modelDeclaration
	for _, node := range file.Decls {
		fn, ok := node.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "Relationships" || fn.Type.Params.NumFields() != 1 {
			continue
		}
		param := fn.Type.Params.List[0]
		if !relationshipParam(param.Type, pkg) {
			continue
		}
		rt := fn.Recv.List[0].Type
		if ptr, ok := rt.(*ast.StarExpr); ok {
			rt = ptr.X
		}
		recv, ok := rt.(*ast.Ident)
		if !ok || fn.Type.Results.NumFields() != 0 || len(param.Names) != 1 || fn.Body == nil {
			return nil, fmt.Errorf("%s: expected Relationships(r orm.Relationships) on a model", fset.Position(fn.Pos()))
		}
		receiver := ""
		if names := fn.Recv.List[0].Names; len(names) == 1 {
			receiver = names[0].Name
		}
		for _, stmt := range fn.Body.List {
			decl, err := parseModelRelation(stmt, recv.Name, receiver, param.Names[0].Name)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", fset.Position(stmt.Pos()), err)
			}
			decl.pos = fset.Position(stmt.Pos())
			out = append(out, decl)
		}
	}
	return out, nil
}

// relationshipParam identifies the ORM declaration interface independently of its local import name.
func relationshipParam(expr ast.Expr, pkg string) bool {
	if pkg == "." {
		id, ok := expr.(*ast.Ident)
		return ok && id.Name == "Relationships"
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == "Relationships"
}

// parseModelRelation accepts direct field selectors so a rename remains visible to Go tooling.
func parseModelRelation(stmt ast.Stmt, parent, receiver, param string) (modelDeclaration, error) {
	var d modelDeclaration
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return d, fmt.Errorf("use direct %s.HasOne or %s.HasMany calls", param, param)
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok {
		return d, fmt.Errorf("expected a relationship call")
	}
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return d, fmt.Errorf("expected a relationship method on %s", param)
	}
	recv, ok := method.X.(*ast.Ident)
	if !ok || recv.Name != param || (method.Sel.Name != "HasOne" && method.Sel.Name != "HasMany" && method.Sel.Name != "MorphMany" && method.Sel.Name != "ManyToMany") {
		return d, fmt.Errorf("expected %s.HasOne, %s.HasMany or MorphMany or ManyToMany", param, param)
	}
	required := 1
	arguments := "a child key"
	if method.Sel.Name == "MorphMany" {
		required = 3
		arguments = "a child key, a kind field, and a stored kind"
	}
	if method.Sel.Name == "ManyToMany" {
		required = 3
		arguments = "a target model and two join keys"
	}
	if len(call.Args) < required || len(call.Args) > required+1 || call.Ellipsis.IsValid() {
		return d, fmt.Errorf("%s expects %s and an optional navigation field", method.Sel.Name, arguments)
	}
	if method.Sel.Name == "ManyToMany" {
		lit, ok := call.Args[0].(*ast.CompositeLit)
		if !ok || len(lit.Elts) != 0 {
			return d, fmt.Errorf("ManyToMany needs an empty target model literal")
		}
		target, ok := lit.Type.(*ast.Ident)
		if !ok {
			return d, fmt.Errorf("ManyToMany needs a target model in this package")
		}
		pivot, from, err := modelField(call.Args[1])
		if err != nil {
			return d, err
		}
		other, to, err := modelField(call.Args[2])
		if err != nil || other != pivot || from == to {
			return d, fmt.Errorf("ManyToMany needs two distinct fields on %s", pivot)
		}
		d = modelDeclaration{parent: parent, child: target.Name, pivot: pivot, sourceKey: from, targetKey: to}
	} else {
		child, key, err := modelField(call.Args[0])
		if err != nil {
			return d, err
		}
		d = modelDeclaration{parent: parent, child: child, key: key, one: method.Sel.Name == "HasOne"}
	}
	child := d.child
	if method.Sel.Name == "MorphMany" {
		target, kind, err := modelField(call.Args[1])
		if err != nil || target != child {
			return d, fmt.Errorf("MorphMany needs a kind field on %s", child)
		}
		value, ok := literalString(call.Args[2])
		if !ok || value == "" {
			return d, fmt.Errorf("MorphMany needs a nonempty stored kind string literal")
		}
		d.kindField, d.kindValue = kind, value
	}
	d.name = child
	if !d.one {
		d.name = inflection.Plural(child)
	}
	if len(call.Args) > required {
		dest := call.Args[required]
		if name, ok := literalString(dest); ok {
			d.name = name
		} else {
			sel, ok := dest.(*ast.SelectorExpr)
			if !ok {
				return d, fmt.Errorf("use a field on the parent receiver or a string literal for the navigation name")
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != receiver || receiver == "" {
				return d, fmt.Errorf("use the model receiver for the navigation field")
			}
			d.name = sel.Sel.Name
		}
		if !token.IsIdentifier(d.name) || !ast.IsExported(d.name) {
			return d, fmt.Errorf("invalid navigation name %q", d.name)
		}
	}
	return d, nil
}

// literalString reads a persisted value or navigation label without evaluating application code.
func literalString(expr ast.Expr) (string, bool) {
	v, ok := expr.(*ast.BasicLit)
	if !ok || v.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(v.Value)
	return value, err == nil
}

// modelField identifies the model and exported field in a selector such as Note{}.OwnerID.
func modelField(expr ast.Expr) (string, string, error) {
	key, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", "", fmt.Errorf("use a child field such as Check{}.MonitorID")
	}
	lit, ok := key.X.(*ast.CompositeLit)
	if !ok || len(lit.Elts) != 0 {
		return "", "", fmt.Errorf("use an empty model literal such as Check{}.MonitorID")
	}
	child, ok := lit.Type.(*ast.Ident)
	if !ok || !ast.IsExported(key.Sel.Name) {
		return "", "", fmt.Errorf("use an exported field on a model in this package")
	}
	return child.Name, key.Sel.Name, nil
}

// inverseName uses the role in a key such as CreatedByID, falling back to the parent for custom column names.
func (d modelDeclaration) inverseName() string {
	if role, ok := strings.CutSuffix(d.key, "ID"); ok && role != "" {
		return role
	}
	return d.parent
}

// stringKeyTypes follows local named types and aliases so schema checks use the key's underlying type.
func stringKeyTypes(file *ast.File) map[string]bool {
	aliases := map[string][]string{}
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, spec := range group.Specs {
			t := spec.(*ast.TypeSpec)
			if base, ok := t.Type.(*ast.Ident); ok {
				aliases[base.Name] = append(aliases[base.Name], t.Name.Name)
			}
		}
	}
	keys := map[string]bool{"string": true}
	pending := []string{"string"}
	for len(pending) > 0 {
		base := pending[0]
		pending = pending[1:]
		for _, name := range aliases[base] {
			if !keys[name] {
				keys[name] = true
				pending = append(pending, name)
			}
		}
	}
	return keys
}

// stringKey recognizes mapped references including nullable references to a named string key.
func (m *model) stringKey(name string) bool {
	name = strings.TrimPrefix(name, "*")
	return name == "string" || m.stringKeys[name]
}
