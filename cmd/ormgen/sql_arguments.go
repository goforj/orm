package main

import (
	"fmt"
	"go/token"
	"slices"
	"strings"
)

// sqlInputName keeps SQL parameters distinct from generated fields, methods,
// and earlier fallback names such as arg1.
func sqlInputName(field string, used []string, read bool) string {
	name := strings.ToLower(field[:1]) + field[1:]
	if field == "ID" {
		name = "id"
	}
	// An input called false would make One: false depend on the caller's value.
	reserved := []string{"ctx", "q", "orm", "statement", "err", "int64", "string", "bool", "float64", "any", "error", "true", "false"}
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

// captureInput gives a deferred read the same ownership of mutable inputs as a
// typed filter. A local copy also works when the package declares its own new.
func (out *sqlMethods) captureInput(name, typ string) string {
	base, pointer := strings.CutPrefix(typ, "*")
	value := name
	if pointer {
		value = "*" + name
	}
	if base == "[]byte" {
		value = out.usePackage("slices") + ".Clone(" + value + ")"
		if !pointer {
			return fmt.Sprintf("%s = %s\n", name, value)
		}
	}
	if pointer {
		return fmt.Sprintf("if %[1]s != nil { captured := %[2]s\n%[1]s = &captured }\n", name, value)
	}
	return ""
}

// useDateArgument emits one private binder for the package. A driver can
// convert a time.Time to the connection's zone before discarding its clock.
func (out *sqlMethods) useDateArgument() {
	if out.dateArgument != "" {
		return
	}
	out.dateArgument = sqlPrivateName(out.app, "_ormDate", "")
	fmt.Fprintf(out, `
// %[1]s binds the calendar day in the caller's location without a zone conversion.
func %[1]s(day *%[2]s.Time) any {
	if day == nil {
		return nil
	}
	return day.Format(%[2]s.DateOnly)
}
`, out.dateArgument, out.usePackage("time"))
}

// sqlArguments separates the method signature, deferred copies and values sent to the driver.
type sqlArguments struct {
	params, inputs []string
	capture, args  string
}

// modelBoolean distinguishes a Go bool from a numeric TINYINT(1) using the
// original column, even when sqlc.arg gives the parameter a different name.
func (c sqlColumn) modelBoolean(m model) bool {
	if c.Table.Name != m.SQL || c.Original == "" || c.Length != 1 || c.scalarName() != "tinyint" || c.Array || c.Slice {
		return false
	}
	for _, f := range m.Fields {
		if f.Kind == "scalar" && f.SQL == c.Original {
			return f.Type == "bool" || f.Type == "*bool"
		}
	}
	return false
}

// arguments assigns stable names before deciding whether the query needs a parameter struct.
func (s sqlStatement) arguments(out *sqlMethods, m model, dialect string, models []model, read, mutation bool) (sqlArguments, error) {
	var params, inputs []string
	var args strings.Builder
	var fields, types, owners []string
	named := len(s.Params) > 2
	for i, p := range s.Params {
		if err := p.checkSlot(dialect, i+1); err != nil {
			return sqlArguments{}, err
		}
		owner, stored := p.Column.storedField(models)
		var t string
		var err error
		switch {
		case owner != "":
			if !mutation {
				return sqlArguments{}, fmt.Errorf("stored field %s cannot be used as a query parameter", p.Column.Original)
			}
			t, err = out.storedType(stored)
		case p.Column.timeInput() || p.Column.dateInput():
			if p.Column.dateInput() {
				out.useDateArgument()
			}
			t = out.usePackage("time") + ".Time"
			if !p.Column.NotNull {
				t = "*" + t
			}
		default:
			// Only the new model SELECT signatures take the logical Go type.
			// Existing writes, reports and WITH methods keep their parameter types.
			if read && dialect == "mysql" && p.Column.modelBoolean(m) {
				p.Column.Type.Name = "bool"
			}
			t, err = p.Column.scalar()
		}
		if err != nil {
			return sqlArguments{}, err
		}
		field := goName(p.Column.Name)
		if !token.IsIdentifier(field) || !token.IsExported(field) || slices.Contains(fields, field) {
			return sqlArguments{}, fmt.Errorf("use distinct sqlc.arg names for ambiguous parameters")
		}
		named = named || slices.Contains(types, t)
		fields = append(fields, field)
		types = append(types, t)
		owners = append(owners, owner)
	}
	var capture strings.Builder
	argument := func(i int, expr string) string {
		if read {
			capture.WriteString(out.captureInput(expr, types[i]))
			expr = "q." + expr
		}
		c := s.Params[i].Column
		if owner := owners[i]; owner != "" {
			return fmt.Sprintf("statement.Value(&ormMapping%s,%q,%s)", owner, c.Original, expr)
		}
		if c.dateInput() {
			if c.NotNull {
				expr = "&" + expr
			}
			return out.dateArgument + "(" + expr + ")"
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
