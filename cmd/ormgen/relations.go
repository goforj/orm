package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strings"
)

// addRelations derives the Go navigation fields from each model's typed relationship declarations.
func addRelations(fset *token.FileSet, file *ast.File, models []model) error {
	tables := make(map[string]*model)
	generate := false
	for i := range models {
		m := &models[i]
		tables[m.Name+"s"] = m
		generate = generate || m.GenerateRelations
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !relationshipMethod(fn) || fn.Body == nil {
			continue
		}
		if fn.Type.Params.NumFields() != 1 || len(fn.Type.Params.List[0].Names) != 1 {
			continue
		}
		store := fn.Type.Params.List[0].Names[0].Name
		aliases := map[string]*model{}
		checked := map[token.Pos]bool{}
		for _, stmt := range fn.Body.List {
			switch stmt := stmt.(type) {
			case *ast.AssignStmt:
				if stmt.Tok == token.DEFINE && len(stmt.Lhs) == 1 && len(stmt.Rhs) == 1 {
					if alias, ok := stmt.Lhs[0].(*ast.Ident); ok {
						aliases[alias.Name] = storeTable(stmt.Rhs[0], store, tables)
					}
				}
			case *ast.ExprStmt:
				call, ok := stmt.X.(*ast.CallExpr)
				if !ok {
					continue
				}
				fn, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				pkg, ok := fn.X.(*ast.Ident)
				if !ok {
					continue
				}
				storeCall := pkg.Name == store && fn.Sel.Name == "HasMany"
				if !storeCall && (pkg.Name != "orm" || !generate) {
					continue
				}
				column := func(pos int) (*model, string) {
					if pos >= len(call.Args) {
						return nil, ""
					}
					expr := call.Args[pos]
					if wrap, ok := expr.(*ast.CallExpr); ok && len(wrap.Args) == 1 {
						if selector, ok := wrap.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Nullable" {
							expr = wrap.Args[0]
						}
					}
					sel, ok := expr.(*ast.SelectorExpr)
					if !ok {
						return nil, ""
					}
					if id, ok := sel.X.(*ast.Ident); ok {
						return aliases[id.Name], sel.Sel.Name
					}
					return storeTable(sel.X, store, tables), sel.Sel.Name
				}
				var last int
				left, right := "many", "one"
				switch fn.Sel.Name {
				case "HasMany":
					last = 2
				case "HasOne":
					last, left = 3, "one"
				case "ManyToMany":
					last, right = 3, "many"
				case "PolymorphicMany":
					last, right = 2, ""
				default:
					continue
				}
				if storeCall && len(call.Args) != 3 {
					return fmt.Errorf("%s: HasMany expects a collection, a key and an inverse", fset.Position(call.Pos()))
				}
				a, name := column(0)
				b, inverse := column(last)
				if storeCall {
					checked[fn.Pos()] = true
					if err := checkHasMany(fset, call, column); err != nil {
						return err
					}
				}
				if a == nil || b == nil {
					return fmt.Errorf("%s: use named fields on a store table or its local alias", fn.Sel.Name)
				}
				if fn.Sel.Name == "HasMany" || fn.Sel.Name == "HasOne" {
					child, fk := column(last - 1)
					if child == nil {
						return fmt.Errorf("%s: expected a typed foreign key", fn.Sel.Name)
					}
					if child.ExplicitKeys == nil {
						child.ExplicitKeys = make(map[string]string)
					}
					keyType := a.Key
					if fn.Sel.Name == "HasOne" {
						owner, key := column(1)
						if owner != a {
							return fmt.Errorf("HasOne: expected a key on %s", a.Name)
						}
						for _, field := range owner.Fields {
							if field.Name == key && field.Kind == "scalar" {
								keyType = field.Type
								break
							}
						}
					}
					if _, wrapped := call.Args[last-1].(*ast.CallExpr); wrapped {
						keyType = "*" + keyType
					}
					child.ExplicitKeys[fk] = keyType
				}
				if err := a.addNavigation(name, b.Name, left); err != nil {
					return fmt.Errorf("%s: %w", fset.Position(call.Args[0].Pos()), err)
				}
				if right != "" {
					if err := b.addNavigation(inverse, a.Name, right); err != nil {
						return fmt.Errorf("%s: %w", fset.Position(call.Args[last].Pos()), err)
					}
				}
			}
		}
		// Check unhandled uses too, since assignments and conditional calls cannot define a static model shape.
		var unsupported error
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			sel, ok := node.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "HasMany" && !checked[sel.Pos()] {
				if recv, ok := sel.X.(*ast.Ident); ok && recv.Name == store && unsupported == nil {
					unsupported = fmt.Errorf("%s: use a direct %s.HasMany call in Relationships", fset.Position(sel.Pos()), store)
				}
			}
			return unsupported == nil
		})
		if unsupported != nil {
			return unsupported
		}

	}
	for i := range models {
		m := &models[i]
		sort.Slice(m.Navigations, func(i, j int) bool { return m.Navigations[i].Name < m.Navigations[j].Name })
		m.Fields = append(m.Fields, m.Navigations...)
	}
	return nil
}

// storeTable resolves a directly named table without guessing from SQL naming conventions.
func storeTable(expr ast.Expr, store string, tables map[string]*model) *model {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != store {
		return nil
	}
	return tables[sel.Sel.Name]
}

// addNavigation rejects collisions before writing the generated model package.
func (m *model) addNavigation(name, target, kind string) error {
	if !m.GenerateRelations {
		return nil
	}
	if m.reserved[name] {
		return fmt.Errorf("relationship field %s.%s conflicts with a method or ignored field", m.Name, name)
	}
	if !ast.IsExported(name) {
		return fmt.Errorf("%s.%s needs an exported relationship name", m.Name, name)
	}
	for _, fields := range [][]field{m.Fields, m.Navigations} {
		for _, f := range fields {
			if f.Name == name {
				return fmt.Errorf("duplicate field %s.%s", m.Name, name)
			}
		}
	}
	m.Navigations = append(m.Navigations, field{Name: name, Type: target, Kind: kind})
	return nil
}

// validateStoreNavigation checks an existing field or lets generation supply a new destination.
func validateStoreNavigation(m *model, name, kind, target string) error {
	for _, f := range m.Fields {
		if f.Name == name {
			if f.Kind != kind || f.Type != target {
				return fmt.Errorf("HasMany destination %s.%s must be a %s relationship to %s", m.Name, name, kind, target)
			}
			return nil
		}
	}
	if !m.GenerateRelations {
		return fmt.Errorf("unknown HasMany destination %s.%s", m.Name, name)
	}
	return nil
}

// checkHasMany checks the argument roles and records the site for keys resolved from the SQL schema.
func checkHasMany(fset *token.FileSet, call *ast.CallExpr, column func(int) (*model, string)) error {
	for i := range call.Args {
		table, _ := column(i)
		if _, plain := call.Args[i].(*ast.SelectorExpr); !plain || table == nil {
			return fmt.Errorf("%s: HasMany argument %d must be a field on this store", fset.Position(call.Args[i].Pos()), i+1)
		}
	}
	a, name := column(0)
	b, inverse := column(2)
	child, key := column(1)
	pos := fset.Position(call.Args[1].Pos())
	if child != b {
		return fmt.Errorf("%s: HasMany key %s.%s belongs to %s; inverse %s.%s requires a key on %s", pos, child.Name, key, child.Name, b.Name, inverse, b.Name)
	}
	if err := validateStoreNavigation(a, name, "many", b.Name); err != nil {
		return fmt.Errorf("%s: %w", fset.Position(call.Args[0].Pos()), err)
	}
	if err := validateStoreNavigation(b, inverse, "one", a.Name); err != nil {
		return fmt.Errorf("%s: %w", fset.Position(call.Args[2].Pos()), err)
	}
	if f, ok := child.fieldNamed(key); ok && (f.Kind != "scalar" || (f.Type != a.Key && f.Type != "*"+a.Key)) {
		return fmt.Errorf("%s: HasMany key %s.%s has type %s; %s.%s requires %s or *%s", pos, child.Name, key, f.Type, a.Name, name, a.Key, a.Key)
	}
	if earlier := child.ExplicitKeys[key]; earlier != "" && strings.TrimPrefix(earlier, "*") != a.Key {
		return fmt.Errorf("%s: HasMany key %s.%s already uses %s; %s requires %s", pos, child.Name, key, earlier, a.Name, a.Key)
	}
	if child.StoreKeyPositions == nil {
		child.StoreKeyPositions = map[string]token.Position{}
	}
	child.StoreKeyPositions[key] = pos
	return nil
}
