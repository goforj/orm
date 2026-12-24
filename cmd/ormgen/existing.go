package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// scalarPackage keeps explicit qualifiers even when the package name differs from the path basename.
type scalarPackage struct {
	path     string
	explicit bool
}

// scalarExpression preserves application scanner types without loading unfinished generated packages.
func scalarExpression(fset *token.FileSet, file *ast.File, expr ast.Expr, serialized bool) (string, map[string]scalarPackage, error) {
	imports := map[string]scalarPackage{}
	var invalid error
	ast.Inspect(expr, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.MapType, *ast.ArrayType, *ast.InterfaceType:
			if serialized {
				return true
			}
			invalid = fmt.Errorf("unsupported scalar type; use a named database/sql Scanner and driver.Valuer type")
			return false
		case *ast.FuncType, *ast.ChanType, *ast.StructType:
			invalid = fmt.Errorf("unsupported scalar type; use a named database/sql Scanner and driver.Valuer type")
			return false
		case *ast.SelectorExpr:
			id, ok := node.X.(*ast.Ident)
			if !ok {
				invalid = fmt.Errorf("unsupported qualified scalar type")
				return false
			}
			found := false
			for _, spec := range file.Imports {
				if fset.File(spec.Pos()) != fset.File(expr.Pos()) {
					continue
				}
				path, _ := strconv.Unquote(spec.Path.Value)
				if importName(spec, path) == id.Name {
					imports[id.Name] = scalarPackage{path, spec.Name != nil}
					found = true
					break
				}
			}
			if !found {
				invalid = fmt.Errorf("cannot resolve scalar type import %s", id.Name)
			}
		}
		return true
	})
	if invalid != nil {
		return "", nil, invalid
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, expr); err != nil {
		return "", nil, err
	}
	return b.String(), imports, nil
}

// KeyName preserves historical ID defaults for models built directly by generator callers.
func (m model) KeyName() string {
	if m.KeyField != "" {
		return m.KeyField
	}
	return "ID"
}

// scalarImports includes only types named by the generated target, avoiding unused scanner imports.
func scalarImports(models []model, native bool) ([]string, error) {
	runtimePath := compatImport
	if native {
		runtimePath = ormImport
	}
	paths := map[string]scalarPackage{}
	for _, m := range models {
		for _, f := range m.Fields {
			if native && !m.TypedColumns && !(len(m.KeyParts) == 0 && f.Name == m.KeyName()) && !containsKeyPart(m, f.Name) {
				continue
			}
			for name, pkg := range f.Imports {
				path := pkg.path
				previous := paths[name]
				if previous.path != "" && previous.path != path {
					return nil, fmt.Errorf("generated type import %s is ambiguous between %s and %s; use distinct import names", name, previous.path, path)
				}
				if (name == "orm" && path != runtimePath) || (name == "gorm" && path != gormImport) || (name == "context" && path != "context") || (name == "time" && path != "time") {
					return nil, fmt.Errorf("generated type import %s conflicts with a runtime import; use a distinct import name", name)
				}
				if name == "orm" || !native && (name == "gorm" || name == "context") {
					continue
				}
				pkg.explicit = pkg.explicit || previous.explicit
				paths[name] = pkg
			}
		}
	}
	var out []string
	for name, pkg := range paths {
		spec := strconv.Quote(pkg.path)
		// A timestamp binding can already import "time". Use the same spelling for generic scanners.
		if pkg.explicit && name != "time" {
			spec = name + " " + spec
		}
		out = append(out, spec)
	}
	sort.Strings(out)
	return out, nil
}

// containsKeyPart identifies types that occur in a generated composite key declaration.
func containsKeyPart(m model, name string) bool {
	for _, part := range m.KeyParts {
		if part.Name == name {
			return true
		}
	}
	return false
}

// Imports resolves scanner types needed by the compatibility generator templates.
func (p bindingPackage) Imports() ([]string, error) { return scalarImports(p.Models, false) }

// nullableValue recognizes established SQL nullable wrappers without guessing arbitrary custom layouts.
func nullableValue(f field) (string, string) {
	name, typ, ok := strings.Cut(f.Type, ".")
	if !ok {
		return "", ""
	}
	switch f.Imports[name].path {
	case "database/sql":
		switch typ {
		case "NullInt64":
			return "Int64", "int64"
		case "NullInt32":
			return "Int32", "int32"
		case "NullInt16":
			return "Int16", "int16"
		case "NullString":
			return "String", "string"
		}
	case "github.com/volatiletech/null/v8":
		switch typ {
		case "Int":
			return "Int", "int"
		case "Int64":
			return "Int64", "int64"
		case "String":
			return "String", "string"
		}
	case "github.com/goforj/null/v6":
		switch typ {
		case "Int", "Int64":
			return "Int64", "int64"
		case "String":
			return "String", "string"
		}
	}
	return "", ""
}

// compatibleReference permits lossless signed integer widening and established nullable key wrappers.
func compatibleReference(child *model, f field, parent *model, required bool) bool {
	typ := f.Type
	value, base := nullableValue(f)
	if value != "" {
		if required {
			return false
		}
		typ = base
	} else {
		if strings.HasPrefix(typ, "*") == required {
			return false
		}
		typ = child.keyBase(strings.TrimPrefix(typ, "*"))
	}
	target := parent.keyBase(parent.Key)
	if target == "string" {
		return typ == "string"
	}
	if target != "int64" && target != "int" {
		return false
	}
	switch typ {
	case "int", "int8", "int16", "int32":
		return true
	case "int64":
		return target == "int64"
	}
	return false
}

// referenceBody preserves NULL while converting application key representations to the owner's key type.
func referenceBody(variable string, f field, key string, nullable bool) string {
	expr := variable + "." + f.Name
	if value, _ := nullableValue(f); value != "" {
		return "if !" + expr + ".Valid{return nil};k:=" + key + "(" + expr + "." + value + ");return &k"
	}
	if f.Type == key {
		return "return &" + expr
	}
	if nullable {
		if f.Type == "*"+key {
			return "return " + expr
		}
		return "if " + expr + "==nil{return nil};k:=" + key + "(*" + expr + ");return &k"
	}
	return "k:=" + key + "(" + expr + ");return &k"
}

// keyConversion avoids redundant casts while preserving safe named key conversions.
func keyConversion(expr, source, target string) string {
	if source == target {
		return expr
	}
	return target + "(" + expr + ")"
}

// AssignCollection preserves the model's choice of value or pointer slices in either backend.
func (m model) AssignCollection(name, receiver string) string {
	f, ok := m.fieldNamed(name)
	if !ok {
		return receiver + "." + name + "=v"
	}
	return f.CollectionAssignment(receiver)
}

// CollectionAssignment points into the loaded rows and allocates at most one pointer slice.
func (f field) CollectionAssignment(receiver string) string {
	dest := receiver + "." + f.Name
	if !f.PointerElements {
		return dest + "=v"
	}
	return fmt.Sprintf("%[1]s=nil;if v!=nil{%[1]s=make([]*%[2]s,len(v));for i:=range v{%[1]s[i]=&v[i]}}", dest, f.Type)
}
