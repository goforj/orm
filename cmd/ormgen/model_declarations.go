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
	inverse                     string
	pivot, sourceKey, targetKey string
	one, belongsTo, native      bool
	pos                         token.Position
}

// modelDeclarations reads the model hook in its own file so import aliases resolve correctly.
func modelDeclarations(fset *token.FileSet, file *ast.File) ([]modelDeclaration, error) {
	var out []modelDeclaration
	for _, node := range file.Decls {
		fn, ok := node.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "Relationships" || fn.Type.Params.NumFields() != 1 {
			continue
		}
		param := fn.Type.Params.List[0]
		paramType, native := relationshipParam(param.Type, file.Imports)
		if paramType != "Relationships" && paramType != "Relations" {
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
			decl.native = native
			if decl.belongsTo && paramType != "Relations" {
				return nil, fmt.Errorf("%s: BelongsTo requires orm.Relations as the Relationships parameter", decl.pos)
			}
			out = append(out, decl)
		}
	}
	return out, nil
}

// relationshipParam identifies the ORM declaration interface independently of its local import name.
func relationshipParam(expr ast.Expr, imports []*ast.ImportSpec) (string, bool) {
	pkg, name := ".", ""
	switch typ := expr.(type) {
	case *ast.Ident:
		name = typ.Name
	case *ast.SelectorExpr:
		if id, ok := typ.X.(*ast.Ident); ok {
			pkg, name = id.Name, typ.Sel.Name
		}
	}
	for _, spec := range imports {
		path, _ := strconv.Unquote(spec.Path.Value)
		if (path == ormImport || path == compatImport) && importName(spec, path) == pkg {
			return name, path == ormImport
		}
	}
	return "", false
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
	if !ok || recv.Name != param {
		return d, fmt.Errorf("expected %s.HasOne or another relationship method on %s", param, param)
	}
	required := 1
	arguments := "a child key"
	switch method.Sel.Name {
	case "HasOne", "HasMany":
	case "MorphMany":
		required, arguments = 3, "a child key, a kind field, and a stored kind"
	case "ManyToMany":
		required, arguments = 3, "a target model and two join keys"
	case "BelongsTo":
		if len(call.Args) < 2 || len(call.Args) > 3 || call.Ellipsis.IsValid() {
			return d, fmt.Errorf("BelongsTo expects a target model, a local key and an optional navigation field")
		}
		target, err := targetModel("BelongsTo", call.Args[0])
		if err != nil {
			return d, err
		}
		key, ok := receiverField(call.Args[1], receiver)
		if !ok {
			return d, fmt.Errorf("BelongsTo needs an exported key on the model receiver")
		}
		d = modelDeclaration{parent: target, child: parent, key: key, belongsTo: true}
		d.name, err = navigationName(call.Args[2:], receiver, d.inverseName())
		return d, err
	default:
		return d, fmt.Errorf("unsupported relationship method %s.%s", param, method.Sel.Name)
	}
	maxArgs := required + 1
	if method.Sel.Name == "MorphMany" {
		maxArgs++
	}
	if len(call.Args) < required || len(call.Args) > maxArgs || call.Ellipsis.IsValid() {
		if method.Sel.Name == "MorphMany" {
			return d, fmt.Errorf("MorphMany expects %s, an optional navigation field and an optional child inverse field", arguments)
		}
		return d, fmt.Errorf("%s expects %s and an optional navigation field", method.Sel.Name, arguments)
	}
	if method.Sel.Name == "ManyToMany" {
		target, err := targetModel("ManyToMany", call.Args[0])
		if err != nil {
			return d, err
		}
		pivot, from, err := modelField(call.Args[1])
		if err != nil {
			return d, err
		}
		other, to, err := modelField(call.Args[2])
		if err != nil || other != pivot || from == to {
			return d, fmt.Errorf("ManyToMany needs two distinct fields on %s", pivot)
		}
		d = modelDeclaration{parent: parent, child: target, pivot: pivot, sourceKey: from, targetKey: to}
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
		if len(call.Args) == 5 {
			target, inverse, err := modelField(call.Args[4])
			if err != nil || target != child {
				return d, fmt.Errorf("MorphMany inverse must be an exported field on %s, such as %s{}.Parent", child, child)
			}
			d.inverse = inverse
		}
	}
	d.name = child
	if !d.one {
		d.name = inflection.Plural(child)
	}
	var err error
	d.name, err = navigationName(call.Args[required:], receiver, d.name)
	return d, err
}

// targetModel restricts navigation targets to mapped types in the current package.
func targetModel(method string, expr ast.Expr) (string, error) {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || len(lit.Elts) != 0 {
		return "", fmt.Errorf("%s needs an empty target model literal", method)
	}
	target, ok := lit.Type.(*ast.Ident)
	if !ok {
		return "", fmt.Errorf("%s needs a target model in this package", method)
	}
	return target.Name, nil
}

// receiverField rejects references to similarly named fields on unrelated models.
func receiverField(expr ast.Expr, receiver string) (string, bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	id, ok := sel.X.(*ast.Ident)
	return sel.Sel.Name, ok && receiver != "" && id.Name == receiver && sel.Sel.IsExported()
}

// navigationName allows the destination to be named before sync creates the field.
func navigationName(args []ast.Expr, receiver, fallback string) (string, error) {
	if len(args) == 0 {
		return fallback, nil
	}
	name, ok := literalString(args[0])
	if !ok {
		if _, ok := args[0].(*ast.SelectorExpr); !ok {
			return "", fmt.Errorf("use a field on the model receiver or a string literal for the navigation name")
		}
		name, ok = receiverField(args[0], receiver)
		if !ok {
			return "", fmt.Errorf("use the model receiver for the navigation field")
		}
	}
	if !token.IsIdentifier(name) || !ast.IsExported(name) {
		return "", fmt.Errorf("invalid navigation name %q", name)
	}
	return name, nil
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
	if d.inverse != "" {
		return d.inverse
	}
	if d.kindField != "" {
		return d.parent
	}
	if role, ok := strings.CutSuffix(d.key, "ID"); ok && role != "" {
		return role
	}
	return d.parent
}

// keyBases follows local aliases without loading an application that may still need generated files.
func keyBases(file *ast.File) map[string]string {
	bases := map[string]string{}
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, spec := range group.Specs {
			t := spec.(*ast.TypeSpec)
			switch base := ast.Unparen(t.Type).(type) {
			case *ast.Ident:
				bases[t.Name.Name] = base.Name
			case *ast.SelectorExpr, *ast.IndexExpr, *ast.IndexListExpr:
				// Leave imported and instantiated types to the consumer's compiler.
				bases[t.Name.Name] = ""
			default:
				bases[t.Name.Name] = "<unsupported>"
			}
		}
	}
	return bases
}

// keyBase stops at imported names and bounds traversal for invalid recursive declarations.
func (m *model) keyBase(name string) string {
	for range len(m.keyBases) + 1 {
		base, ok := m.keyBases[name]
		if !ok {
			return name
		}
		name = base
	}
	return "<unsupported>"
}

// stringKey recognizes mapped references including nullable references to a named string key.
func (m *model) stringKey(name string) bool {
	name = strings.TrimPrefix(name, "*")
	return m.keyBase(name) == "string"
}
