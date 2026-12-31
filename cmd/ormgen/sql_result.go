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

// dateInput identifies calendar dates that must keep the caller's local day.
func (c sqlColumn) dateInput() bool {
	return !c.Array && !c.Slice && c.scalarName() == "date"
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
	fields              []field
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
	layout := modelLayout{fields: make([]field, len(fields))}
	for i, c := range s.Columns {
		slot, ok := slots[c.Original]
		if !ok || c.Table.Name != m.SQL || c.Name != c.Original {
			return modelLayout{}, false
		}
		delete(slots, c.Original)
		field := fields[slot]
		layout.fields[i] = field
		key := len(m.KeyParts) == 0 && field.Name == m.KeyName() || containsKeyPart(m, field.Name)
		if key && !c.NotNull {
			layout.optional = true
		}
		layout.reordered = layout.reordered || i != slot
	}
	return layout, true
}

// storedField resolves sqlc's original column even when the SQL uses an alias.
func (c sqlColumn) storedField(models []model) (string, field) {
	for _, m := range models {
		if m.SQL != c.Table.Name || m.storage[c.Original] == "" {
			continue
		}
		for _, f := range m.Fields {
			if f.SQL == c.Original {
				return m.Name, f
			}
		}
	}
	return "", field{}
}

// embeddedModel checks the expanded columns before assigning any scan destinations.
func (c sqlColumn) embeddedModel(models []model) (model, modelLayout, error) {
	for _, m := range models {
		if m.SQL != c.Embed.Name || m.Keyless {
			continue
		}
		flat := sqlStatement{Columns: c.Expanded}
		layout, ok := flat.matchModel(m)
		if !ok {
			return model{}, modelLayout{}, fmt.Errorf("sqlc.embed(%s) requires every table column to be mapped. Select individual columns with distinct aliases for a projection", m.SQL)
		}
		return m, layout, nil
	}
	return model{}, modelLayout{}, fmt.Errorf("sqlc.embed(%s) requires a keyed model in this package", c.Embed.Name)
}

// embedMapping keeps sqlc's physical order local to embedded scans. Copying the
// prepared mapping once preserves storage rules and the builder's key order.
func (out *sqlMethods) embedMapping(m model, layout modelLayout) string {
	if !layout.reordered {
		return "ormMapping" + m.Name
	}
	if name := out.embedMappings[m.Name]; name != "" {
		return name
	}
	if out.embedMappings == nil {
		out.embedMappings = make(map[string]string)
	}
	name := sqlPrivateName(out.app, "ormEmbedded"+m.Name, "")
	out.embedMappings[m.Name] = name
	fmt.Fprintf(out, "\n// %s scans sqlc.embed in the database's column order.\n", name)
	fmt.Fprintf(out, "var %s = func() orm.Model[%s] {\nm := ormMapping%s\n", name, m.Name, m.Name)
	if len(m.KeyParts) == 0 {
		fmt.Fprintln(out, "m.Keys = m.Columns[:1:1]")
	}
	fmt.Fprintf(out, "m.Columns = []string{%s}\nm.Bind = ", columnLiterals(layout.fields))
	emitModelBind(&out.Buffer, m.Name, layout.fields)
	fmt.Fprintln(out, "\nreturn m\n}()")
	return name
}

// sqlResult describes the Go row and how the driver should populate it.
type sqlResult struct {
	name           string
	full           bool
	size           int
	bind           string
	suggestedOrder string
}

// nullableModelError suggests only an embed that sqlc can expand. The macro
// takes a local name, even when the SQL uses a schema-qualified table.
func (s sqlStatement) nullableModelError(m model, source string) error {
	if s.tables[m.SQL] > len(s.Columns) {
		return fmt.Errorf("%s has a nullable key and maps only part of %s. Give the key a distinct SQL alias for a projection", m.Name, m.SQL)
	}
	if source == "" || strings.HasSuffix(source, "."+m.SQL) {
		source = m.SQL
	}
	embed := "sqlc.embed(" + source + ")"
	if !token.IsIdentifier(source) {
		embed = "a simple table alias such as t with sqlc.embed(t)"
	}
	return fmt.Errorf("%s has a nullable key in this result. Use %s for a *%s field or give the key a distinct SQL alias for a projection", m.Name, embed, m.Name)
}

// result reuses a mapped record only when every column has known provenance.
func (s sqlStatement) result(out *sqlMethods, m model, dialect string, models []model, read bool) (sqlResult, error) {
	if s.Cmd == ":exec" || s.Cmd == ":execrows" {
		return sqlResult{}, nil
	}
	if m.SQL == "" {
		return s.projection(out, m, models)
	}
	layout, complete := s.matchModel(m)
	if !complete {
		return s.projection(out, m, models)
	}
	selection := modelSelection{dialect: dialect, table: m.SQL, columns: s.Columns, required: !layout.optional}
	tokens := outerSQL(dialect, s.Text)
	source, direct := selection.source(tokens)
	if !direct {
		if clauseIndex(tokens, setOperator) >= 0 {
			return sqlResult{}, fmt.Errorf("cannot map %s to one source row in every set branch. Select the same columns from a preserved table in each branch, or filter with EXISTS or NOT EXISTS", m.Name)
		}
		return sqlResult{}, fmt.Errorf("cannot map %s to one source row. Select the original columns directly from one table alias, or rename a column with AS for a projection. Derived tables cannot prove row identity", m.Name)
	}
	if layout.optional {
		return sqlResult{}, s.nullableModelError(m, source)
	}
	if !layout.reordered {
		return sqlResult{name: m.Name, full: true}, nil
	}
	var columns []string
	if source != "" {
		source += "."
	}
	for _, field := range m.scanFields() {
		columns = append(columns, source+sqlIdentifier(dialect, field.SQL))
	}
	order := strings.Join(columns, ", ")
	if read {
		return sqlResult{}, fmt.Errorf("to return %s, select the mapped columns in this order: %s", m.Name, order)
	}
	// WITH and RETURNING already have context-first callers that depend
	// on the projection type. Let the author opt in by reordering the SQL.
	result, err := s.projection(out, m, models)
	result.suggestedOrder = order
	return result, err
}

// projection keeps partial rows, aliases and aggregates distinct from the model.
func (s sqlStatement) projection(out *sqlMethods, m model, models []model) (sqlResult, error) {
	result := m.Name + s.Name
	var bind, fields strings.Builder
	size := 0
	seen := map[string]bool{}
	for i, c := range s.Columns {
		field := goName(c.Name)
		if c.Embed.Name != "" {
			embedded, layout, err := c.embeddedModel(models)
			if err != nil {
				return sqlResult{}, err
			}
			field = embedded.Name
			if seen[field] {
				return sqlResult{}, fmt.Errorf("duplicate embedded model %s", field)
			}
			seen[field] = true
			prefix, method := "", "Model"
			if layout.optional {
				prefix, method = "*", "Optional"
			}
			fmt.Fprintln(&fields, field, prefix+field)
			fmt.Fprintf(&bind, "d.%s(&%s, &row.%s)\n", method, out.embedMapping(embedded, layout), field)
			size += len(c.Expanded)
			continue
		}
		size++
		if !token.IsIdentifier(field) || !token.IsExported(field) || seen[field] {
			return sqlResult{}, fmt.Errorf("give column %d a distinct SQL alias", i+1)
		}
		seen[field] = true
		if owner, stored := c.storedField(models); owner != "" {
			typ, err := out.storedType(stored)
			if err != nil {
				return sqlResult{}, err
			}
			if !c.NotNull && stored.storageNeedsPointer {
				typ = "*" + typ
			}
			fmt.Fprintln(&fields, field, typ)
			fmt.Fprintf(&bind, "d.Stored(&ormMapping%s, %q, &row.%s)\n", owner, c.Original, field)
			continue
		}
		t, err := c.scalar()
		if err != nil {
			return sqlResult{}, err
		}
		fmt.Fprintln(&fields, field, t)
		fmt.Fprintf(&bind, "d.Field(&row.%s)\n", field)
	}
	fmt.Fprintf(out, "\n// %s contains the columns returned by %s.\ntype %s struct {\n%s}\n", result, s.Name, result, fields.String())
	return sqlResult{name: result, size: size, bind: bind.String()}, nil
}
