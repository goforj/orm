package main

import (
	"fmt"
	"go/token"
	"regexp"
	"strings"
)

// sqlTypeSize matches numeric length and precision modifiers retained by SQLite.
var sqlTypeSize = regexp.MustCompile(`\(\s*[0-9]+\s*(,\s*[0-9]+\s*)?\)$`)

// scalarName keeps qualified names and unknown modifiers subject to the same type checks.
func (c sqlColumn) scalarName() string {
	name := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(c.Type.Name)), "pg_catalog.")
	if strings.HasSuffix(name, ")") {
		name = strings.TrimSpace(sqlTypeSize.ReplaceAllString(name, ""))
	}
	return name
}

// timeInput accepts instants as driver parameters. Aggregate results can be
// text even for timestamp columns, so result types still require explicit casts.
func (c sqlColumn) timeInput() bool {
	if c.Array || c.Slice {
		return false
	}
	switch c.scalarName() {
	case "datetime", "timestamp", "timestamptz", "timestamp with time zone", "timestamp without time zone":
		return true
	}
	return false
}

// scalar refuses unknown types instead of silently scanning into an incorrect type.
func (c sqlColumn) scalar() (string, error) {
	if c.Array || c.Slice {
		return "", fmt.Errorf("unsupported array or slice parameter %q", c.Name)
	}
	var t string
	switch c.scalarName() {
	case "integer", "int", "int2", "int4", "int8", "bigint", "smallint", "tinyint", "mediumint", "bigint signed", "signed", "serial", "bigserial":
		t = "int64"
	case "bigint unsigned", "int unsigned":
		t = "uint64"
	case "text", "var_string", "varchar", "char", "bpchar", "character varying", "longtext", "mediumtext", "tinytext", "uuid", "numeric", "decimal":
		t = "string"
	case "blob", "bytea", "binary", "varbinary", "mediumblob", "longblob", "tinyblob", "json", "jsonb":
		t = "[]byte"
	case "float", "float4", "float8", "double", "double precision", "real":
		t = "float64"
	case "bool", "boolean":
		t = "bool"
	}
	if c.Unsigned && t == "int64" {
		t = "uint64"
	}
	if t == "" {
		return "", fmt.Errorf("unsupported column %q of type %q, use an explicit SQL cast", c.Name, c.Type.Name)
	}
	if !c.NotNull {
		t = "*" + t
	}
	return t, nil
}

// modelLayout separates an absent record from a full row in the wrong scan order.
type modelLayout struct {
	optional, reordered bool
}

// matchModel requires each mapped column exactly once, under its own name.
// A nullable key means an outer join can return an absent record.
func (s sqlStatement) matchModel(m model) (modelLayout, bool) {
	fields := m.scanFields()
	if len(fields) != len(s.Columns) || len(fields) == 0 {
		return modelLayout{}, false
	}
	slots := make(map[string]int, len(fields))
	for i, f := range fields {
		slots[f.SQL] = i
	}
	var layout modelLayout
	for i, c := range s.Columns {
		slot, ok := slots[c.Original]
		if !ok || c.Table.Name != m.SQL || c.Name != c.Original {
			return modelLayout{}, false
		}
		delete(slots, c.Original)
		field := fields[slot]
		key := len(m.KeyParts) == 0 && field.Name == m.KeyName() || containsKeyPart(m, field.Name)
		if key && !c.NotNull {
			layout.optional = true
		}
		layout.reordered = layout.reordered || i != slot
	}
	return layout, true
}

// storedField resolves sqlc's original column even when the SQL uses an alias.
func (c sqlColumn) storedField(models []model) (string, string) {
	for _, m := range models {
		if m.SQL != c.Table.Name || m.storage[c.Original] == "" {
			continue
		}
		for _, f := range m.Fields {
			if f.SQL == c.Original {
				return m.Name, f.Type
			}
		}
	}
	return "", ""
}

// embeddedModel requires sqlc's physical expansion to agree with the ORM binding.
func (c sqlColumn) embeddedModel(models []model) (model, bool, error) {
	for _, m := range models {
		if m.SQL != c.Embed.Name || m.Keyless {
			continue
		}
		flat := sqlStatement{Columns: c.Expanded}
		layout, ok := flat.matchModel(m)
		if !ok || layout.reordered {
			return model{}, false, fmt.Errorf("sqlc.embed(%s) requires the mapped columns in schema order", m.SQL)
		}
		return m, layout.optional, nil
	}
	return model{}, false, fmt.Errorf("sqlc.embed(%s) requires a keyed model in this package", c.Embed.Name)
}

// sqlResult describes the Go row and how the driver should populate it.
type sqlResult struct {
	name string
	full bool
	size int
	bind string
}

// result reuses a mapped record only when every column has known provenance.
func (s sqlStatement) result(out *sqlMethods, m model, models []model, read bool) (sqlResult, error) {
	if s.Cmd == ":exec" || s.Cmd == ":execrows" {
		return sqlResult{}, nil
	}
	if m.SQL != "" {
		if layout, ok := s.matchModel(m); ok {
			switch {
			case layout.optional:
				return sqlResult{}, fmt.Errorf("%s has a nullable key in this result. Use sqlc.embed with the table alias for a *%s field or select individual columns", m.Name, m.Name)
			case !layout.reordered:
				return sqlResult{name: m.Name, full: true}, nil
			case read:
				var columns []string
				for _, field := range m.scanFields() {
					columns = append(columns, field.SQL)
				}
				return sqlResult{}, fmt.Errorf("to return %s, select the mapped columns in this order: %s", m.Name, strings.Join(columns, ", "))
			}
		}
	}
	return s.projection(out, m, models)
}

// projection keeps partial rows, aliases and aggregates distinct from the model.
func (s sqlStatement) projection(out *sqlMethods, m model, models []model) (sqlResult, error) {
	result := m.Name + s.Name
	var bind strings.Builder
	size := 0
	fmt.Fprintf(out, "\n// %s contains the columns returned by %s.\ntype %s struct {\n", result, s.Name, result)
	seen := map[string]bool{}
	for i, c := range s.Columns {
		field := goName(c.Name)
		if c.Embed.Name != "" {
			embedded, optional, err := c.embeddedModel(models)
			if err != nil {
				return sqlResult{}, err
			}
			field = embedded.Name
			if seen[field] {
				return sqlResult{}, fmt.Errorf("duplicate embedded model %s", field)
			}
			seen[field] = true
			prefix, method := "", "Model"
			if optional {
				prefix, method = "*", "Optional"
			}
			fmt.Fprintln(out, field, prefix+field)
			fmt.Fprintf(&bind, "d.%s(&ormMapping%s, &row.%s)\n", method, field, field)
			size += len(c.Expanded)
			continue
		}
		size++
		if !token.IsIdentifier(field) || !token.IsExported(field) || seen[field] {
			return sqlResult{}, fmt.Errorf("give column %d a distinct SQL alias", i+1)
		}
		seen[field] = true
		if owner, typ := c.storedField(models); owner != "" {
			fmt.Fprintln(out, field, typ)
			fmt.Fprintf(&bind, "d.Stored(&ormMapping%s, %q, &row.%s)\n", owner, c.Original, field)
			continue
		}
		t, err := c.scalar()
		if err != nil {
			return sqlResult{}, err
		}
		fmt.Fprintln(out, field, t)
		fmt.Fprintf(&bind, "d.Field(&row.%s)\n", field)
	}
	fmt.Fprintln(out, "}")
	return sqlResult{name: result, size: size, bind: bind.String()}, nil
}
