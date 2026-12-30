package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// sqlInputName keeps SQL parameters distinct from generated fields, methods,
// and earlier fallback names such as arg1.
func sqlInputName(field string, used []string, read bool) string {
	name := strings.ToLower(field[:1]) + field[1:]
	if field == "ID" {
		name = "id"
	}
	reserved := []string{"ctx", "q", "orm", "statement", "int64", "string", "bool", "float64", "any", "error"}
	if read {
		switch name {
		case "source", "rows", "captured", "new", "nil", "slices":
			name += "Value"
		}
	}
	if !token.IsIdentifier(name) || slices.Contains(reserved, name) {
		name = fmt.Sprintf("arg%d", len(used)+1)
	}
	for slices.Contains(used, name) {
		name += "Value"
	}
	return name
}

// sqlSlicesName avoids package declarations and imports that the generated
// file may need for model field types. SQL argument names never start with _.
func sqlSlicesName(app *ast.File) string {
	return sqlPrivateName(app, "slices", "slices")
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

// captureInput gives a deferred read the same ownership of mutable inputs as a
// typed filter. A local copy also works when the package declares its own new.
func (out *sqlMethods) captureInput(name, typ string) string {
	base, pointer := strings.CutPrefix(typ, "*")
	value := name
	if pointer {
		value = "*" + name
	}
	if base == "[]byte" {
		if out.slicesName == "" {
			out.slicesName = sqlSlicesName(out.app)
		}
		value = out.slicesName + ".Clone(" + value + ")"
		if !pointer {
			return fmt.Sprintf("%s = %s\n", name, value)
		}
	}
	if pointer {
		return fmt.Sprintf("if %[1]s != nil { captured := %[2]s\n%[1]s = &captured }\n", name, value)
	}
	return ""
}

// sqlArguments separates the method signature, deferred copies and values sent to the driver.
type sqlArguments struct {
	params, inputs []string
	capture, args  string
}

// arguments assigns stable names before deciding whether the query needs a parameter struct.
func (s sqlStatement) arguments(out *sqlMethods, m model, dialect string, models []model, read, mutation bool) (sqlArguments, error) {
	var params, inputs []string
	var args strings.Builder
	var fields, types []string
	named := len(s.Params) > 2
	for i, p := range s.Params {
		if err := p.checkSlot(dialect, i+1); err != nil {
			return sqlArguments{}, err
		}
		owner, t := p.Column.storedField(models)
		if owner == "" && p.Column.timeInput() {
			out.needsTime = true
			t = "time.Time"
			if !p.Column.NotNull {
				t = "*time.Time"
			}
		} else if owner == "" {
			var err error
			t, err = p.Column.scalar()
			if err != nil {
				return sqlArguments{}, err
			}
		} else if !mutation {
			return sqlArguments{}, fmt.Errorf("stored field %s cannot be used as a query parameter", p.Column.Original)
		}
		field := goName(p.Column.Name)
		if !token.IsIdentifier(field) || !token.IsExported(field) || slices.Contains(fields, field) {
			return sqlArguments{}, fmt.Errorf("use distinct sqlc.arg names for ambiguous parameters")
		}
		named = named || slices.Contains(types, t)
		fields = append(fields, field)
		types = append(types, t)
	}
	var capture strings.Builder
	argument := func(i int, expr string) string {
		if read {
			capture.WriteString(out.captureInput(expr, types[i]))
			return "q." + expr
		}
		c := s.Params[i].Column
		if owner, _ := c.storedField(models); owner != "" {
			return fmt.Sprintf("statement.Value(&ormMapping%s,%q,%s)", owner, c.Original, expr)
		}
		return expr
	}
	if named {
		input := m.Name + s.Name + "Params"
		fmt.Fprintf(out, "\n// %s names the inputs to %s.\ntype %s struct {\n", input, s.Name, input)
		params = append(params, "params "+input)
		inputs = append(inputs, "params")
		for i, f := range fields {
			fmt.Fprintln(out, f, types[i])
			fmt.Fprintf(&args, ", %s", argument(i, "params."+f))
		}
		fmt.Fprintln(out, "}")
	} else {
		for i, f := range fields {
			name := sqlInputName(f, inputs, read)
			params = append(params, name+" "+types[i])
			inputs = append(inputs, name)
			fmt.Fprintf(&args, ", %s", argument(i, name))
		}
	}
	return sqlArguments{params: params, inputs: inputs, capture: capture.String(), args: args.String()}, nil
}
