package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// storageRule retains the source location until schema validation can resolve the selector.
type storageRule struct {
	model, field, chain, serializer string
	pos                             token.Position
}

// storageNeedsPointer wraps a stored projection only when the Go value
// cannot represent NULL. Keep imported types intact without requiring a
// working build of the application or assuming an imported name is a struct.
func storageNeedsPointer(fset *token.FileSet, file *ast.File, expr ast.Expr, localTypes map[string]*ast.TypeSpec) bool {
	base, pointers, _ := scalarBase(expr, localTypes)
	if pointers > 0 {
		return false
	}
	switch typ := base.(type) {
	case *ast.ArrayType:
		return typ.Len != nil
	case *ast.InterfaceType, *ast.MapType:
		return false
	case *ast.Ident:
		return typ.Name != "any"
	case *ast.SelectorExpr:
		// The model generator already identifies time.Time, including aliases.
		return scalarImport(fset, file, base, "Time", "time") != ""
	}
	return true
}

// storageRules accepts only unconditional statements so generation never executes user code.
func storageRules(fset *token.FileSet, file *ast.File) ([]storageRule, error) {
	var rules []storageRule
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "Fields" || fn.Type.Params.NumFields() == 0 {
			continue
		}
		param := fn.Type.Params.List[0]
		name, native := relationshipParam(param.Type, file.Imports)
		if name != "Fields" || !native {
			continue
		}
		recv := fn.Recv.List[0]
		typ := recv.Type
		if ptr, ok := typ.(*ast.StarExpr); ok {
			typ = ptr.X
		}
		model, ok := typ.(*ast.Ident)
		if !ok || fn.Type.Params.NumFields() != 1 || len(recv.Names) != 1 || len(param.Names) != 1 || fn.Type.Results.NumFields() != 0 || fn.Body == nil || len(fn.Body.List) == 0 {
			return nil, fmt.Errorf("%s: expected func (m Model) Fields(f orm.Fields) with storage declarations", fset.Position(fn.Pos()))
		}
		for _, stmt := range fn.Body.List {
			r := storageRule{model: model.Name, pos: fset.Position(stmt.Pos())}
			if err := r.parse(stmt, recv.Names[0].Name, param.Names[0].Name); err != nil {
				return nil, fmt.Errorf("%s: %w", r.pos, err)
			}
			rules = append(rules, r)
		}
	}
	return rules, nil
}

// parse walks from the last transformation back to the model selector.
func (r *storageRule) parse(stmt ast.Stmt, receiver, param string) error {
	invalid := fmt.Errorf("use %s.Field(%s.Name) with JSON or Codec first, then Compress and Encrypt as needed", param, receiver)
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return invalid
	}
	call, ok := expr.X.(*ast.CallExpr)
	var compressed, encrypted bool
	for ok {
		method, valid := call.Fun.(*ast.SelectorExpr)
		if !valid || call.Ellipsis.IsValid() || len(call.Args) > 1 {
			return invalid
		}
		op := method.Sel.Name
		switch op {
		case "Field":
			owner, ok := method.X.(*ast.Ident)
			if !ok || owner.Name != param || len(call.Args) != 1 || r.chain == "" {
				return invalid
			}
			sel, ok := call.Args[0].(*ast.SelectorExpr)
			if !ok || !sel.Sel.IsExported() {
				return invalid
			}
			obj, ok := sel.X.(*ast.Ident)
			if !ok || obj.Name != receiver {
				return invalid
			}
			r.field = sel.Sel.Name
			return nil
		case "JSON", "Codec":
			if r.serializer != "" || op == "JSON" && len(call.Args) != 0 || op == "Codec" && len(call.Args) != 1 {
				return invalid
			}
			r.serializer = op
		case "Compress":
			if compressed || r.serializer != "" {
				return invalid
			}
			compressed = true
		case "Encrypt":
			if encrypted || compressed || r.serializer != "" {
				return invalid
			}
			encrypted = true
		default:
			return invalid
		}
		arg := ""
		if len(call.Args) == 1 {
			id, ok := call.Args[0].(*ast.Ident)
			if !ok || id.Name == "nil" || id.Name == receiver || id.Name == param {
				return fmt.Errorf("%s override must name a package-level provider", op)
			}
			arg = id.Name
		}
		r.chain = "." + op + "(" + arg + ")" + r.chain
		call, ok = method.X.(*ast.CallExpr)
	}
	return invalid
}

// applyStorage rejects stale, ambiguous and non-writable field declarations.
func applyStorage(models []model, rules []storageRule, dialect string) error {
	for _, r := range rules {
		var target *model
		for i := range models {
			if models[i].Name == r.model {
				target = &models[i]
				break
			}
		}
		if target == nil {
			return fmt.Errorf("%s: unknown storage model %s", r.pos, r.model)
		}
		m := target
		f, ok := m.fieldNamed(r.field)
		if !ok || f.Kind != "scalar" || f.Mapper == "GeneratedField" || f.Mapper == "SoftDeleteField" || !m.Keyless && (containsKeyPart(*m, r.field) || len(m.KeyParts) == 0 && m.KeyName() == r.field) {
			return fmt.Errorf("%s: %s.%s must be a writable non-key column", r.pos, m.Name, r.field)
		}
		if slices.ContainsFunc(m.referenceColumns, func(name string) bool {
			return name == f.SQL || dialect != "postgres" && strings.EqualFold(name, f.SQL)
		}) {
			return fmt.Errorf("%s: %s.%s participates in a relationship and must remain comparable", r.pos, m.Name, r.field)
		}
		typ := strings.TrimPrefix(f.Type, "*")
		if r.serializer == "" && typ != "string" && typ != "[]byte" {
			return fmt.Errorf("%s: %s.%s requires string, []byte or a pointer to either", r.pos, m.Name, r.field)
		}
		binary := storageColumn("[]byte", f.columnType)
		supported := storageColumn(typ, f.columnType)
		if r.serializer != "" {
			supported = binary || storageColumn("string", f.columnType) || r.chain == ".JSON()" && (f.columnType == "JSON" || f.columnType == "JSONB")
		}
		if !supported {
			return fmt.Errorf("%s: %s.%s maps to %s.%s (%s). Use variable-length text for string or binary storage for []byte", r.pos, m.Name, r.field, m.SQL, f.SQL, f.columnType)
		}
		if m.storage == nil {
			m.storage = map[string]string{}
		}
		if _, ok := m.storage[f.SQL]; ok {
			return fmt.Errorf("%s: duplicate storage declaration for %s.%s", r.pos, m.Name, r.field)
		}
		literal := "orm.FieldStorage{}"
		if binary {
			literal = "orm.FieldStorage{Binary:true}"
		} else if dialect == "sqlite" && r.chain == ".JSON()" && storageColumn("string", f.columnType) {
			literal = "orm.FieldStorage{Text:true}"
		}
		m.storage[f.SQL] = literal + r.chain
	}
	return nil
}

// storageColumn excludes fixed-width padding and non-text types such as UUID and JSON
// that scaffold as strings but cannot reliably store arbitrary base64 payloads.
func storageColumn(goType, sqlType string) bool {
	switch sqlType {
	case "TINYTEXT", "MEDIUMTEXT", "LONGTEXT", "TEXT", "VARCHAR", "CHARACTER VARYING":
		return goType == "string"
	case "VARBINARY", "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BYTEA":
		return goType == "[]byte"
	}
	return false
}
