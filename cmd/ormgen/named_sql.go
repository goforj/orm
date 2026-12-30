package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// sqlColumn captures the subset of sqlc metadata needed to bind generated methods.
type sqlColumn struct {
	Name        string
	Original    string `json:"original_name"`
	NotNull     bool   `json:"not_null"`
	Type, Table struct{ Name string }
	Embed       struct{ Name string } `json:"embed_table"`
	Unsigned    bool
	Array       bool        `json:"is_array"`
	Slice       bool        `json:"is_sqlc_slice"`
	Expanded    []sqlColumn `json:"-"`
}

// sqlParam pairs sqlc's binding slot with its inferred type.
type sqlParam struct {
	Number int
	Column sqlColumn
}

// checkSlot prevents numbered placeholders from binding a different argument.
// MySQL binds anonymous placeholders in textual order.
func (p sqlParam) checkSlot(dialect string, slot int) error {
	if dialect != "mysql" && p.Number != slot {
		return fmt.Errorf("parameter %d uses slot %d, use sequential placeholders or sqlc.arg throughout", slot, p.Number)
	}
	return nil
}

// sqlStatement keeps sqlc responsible for parsing SQL and expanding stars.
type sqlStatement struct {
	variants        []sqlVariant
	Name, Text, Cmd string
	tables          map[string]int
	Columns         []sqlColumn
	Params          []sqlParam
}

// queryFile limits reads of unrelated dumps and migration scripts to the opening line.
func queryFile(path string, modelBacked bool) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	var buf [256]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, false, err
	}
	first, _, _ := bytes.Cut(buf[:n], []byte("\n"))
	group := string(bytes.TrimSpace(first)) == "-- orm:queries"
	if !modelBacked && !group {
		return nil, false, nil
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	return append(buf[:n], rest...), group, nil
}

// standalonePackage uses the directory name only when no Go source declares the package.
func standalonePackage(dir string, files []os.DirEntry) (string, error) {
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "queries_gen.go" {
			continue
		}
		active, err := build.Default.MatchFile(dir, name)
		if err != nil {
			return "", err
		}
		if !active {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.PackageClauseOnly)
		if err != nil {
			return "", err
		}
		return parsed.Name.Name, nil
	}
	return filepath.Base(dir), nil
}

// sqlMethods tracks imports required by the generated statement signatures.
type sqlMethods struct {
	bytes.Buffer
	app        *ast.File
	needsTime  bool
	slicesName string
}

// addNamedSQL leaves standalone sqlc files alone unless their author opts in.
func addNamedSQL(db *catalog, dir string, app *ast.File, models []model, source []byte) ([]byte, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pkg string
	if app != nil {
		pkg = app.Name.Name
	}
	methods := sqlMethods{app: app}
	owners := make(map[string]model, len(models))
	tables := make(map[string]string, len(models))
	for _, m := range models {
		owners[m.Name] = m
		tables[m.SQL] = m.Name
	}
	var schema string
	variantSchemas := map[string]string{}
	seen := make(map[string]string)
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		stem := strings.TrimSuffix(name, ".sql")
		owner := goName(stem)
		m, modelBacked := owners[owner]
		tableOwner, tableBacked := tables[stem]
		data, group, err := queryFile(filepath.Join(dir, name), modelBacked || tableBacked)
		if err != nil {
			return nil, err
		}
		// Existing model filenames and explicit report groups keep their ownership.
		if !group && !modelBacked && tableBacked {
			owner = tableOwner
			m, modelBacked = owners[owner]
		}
		if !group && (!modelBacked || !bytes.Contains(data, []byte("-- name:"))) {
			continue
		}
		if modelBacked && m.Keyless {
			return nil, fmt.Errorf("%s: named SQL requires a keyed model or a standalone group", name)
		}
		if group && modelBacked {
			return nil, fmt.Errorf("%s: SQL group conflicts with model %s", name, owner)
		}
		if prev, ok := seen[owner]; ok {
			return nil, fmt.Errorf("%s and %s both generate %s", prev, name, owner)
		}
		seen[owner] = name
		if schema == "" {
			schema, err = db.sqlSchema()
			if err != nil {
				return nil, err
			}
		}
		if group {
			if pkg == "" {
				pkg, err = standalonePackage(dir, files)
				if err != nil {
					return nil, err
				}
			}
			if !token.IsIdentifier(owner) || !token.IsExported(owner) || !token.IsIdentifier(pkg) || pkg == "_" {
				return nil, fmt.Errorf("%s: use Go identifiers for the query file and package directory", name)
			}
			m.Name = owner
			fmt.Fprintf(&methods, `
// %[1]s groups the statements in %[2]s.
type %[1]s struct{}

// %[1]sQuery runs %[2]s on the current session.
type %[1]sQuery struct { orm.SQLGroup[%[1]s]; db orm.DB }

// Query binds the report to a pool or transaction.
func (%[1]s) Query(db orm.DB) %[1]sQuery {
	return %[1]sQuery{db:db}
}
`, owner, name)
		}
		stmts, err := analyzeSQL(db.dialect, schema, name, data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, other := range db.variants {
			if _, ok := variantSchemas[other.dialect]; !ok {
				variantSchemas[other.dialect], err = other.sqlSchema()
				if err != nil {
					return nil, err
				}
			}
			variants, err := analyzeSQL(other.dialect, variantSchemas[other.dialect], name, data)
			if err != nil {
				return nil, fmt.Errorf("%s (%s): %w", name, other.dialect, err)
			}
			if len(variants) != len(stmts) {
				return nil, fmt.Errorf("%s: statement count differs for %s", name, other.dialect)
			}
			for i, v := range variants {
				if err := stmts[i].addVariant(other.dialect, v); err != nil {
					return nil, fmt.Errorf("%s: %s (%s): %w", name, stmts[i].Name, other.dialect, err)
				}
			}
		}
		for _, stmt := range stmts {
			if err := stmt.render(&methods, m, name, db.dialect, models); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", name, stmt.Name, err)
			}
		}
	}
	if methods.Len() == 0 {
		return source, nil
	}
	header := []byte("package " + pkg + "\n")
	if len(source) == 0 {
		source = []byte(fmt.Sprintf("%spackage %s\nimport %q\n", syncHeader, pkg, ormImport))
	}
	file, err := parser.ParseFile(token.NewFileSet(), "queries_gen.go", source, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	imports := map[string]bool{}
	for _, imp := range file.Imports {
		imports[imp.Path.Value] = true
	}
	var extra bytes.Buffer
	extra.Write(header)
	if !imports[`"context"`] {
		fmt.Fprintln(&extra, `import "context"`)
	}
	if name := methods.slicesName; name != "" && !imports[`"slices"`] {
		if name == "slices" {
			fmt.Fprintln(&extra, `import "slices"`)
		} else {
			fmt.Fprintf(&extra, "import %s %q\n", name, "slices")
		}
	}
	if methods.needsTime && !imports[`"time"`] {
		fmt.Fprintln(&extra, `import "time"`)
	}
	source = bytes.Replace(source, header, extra.Bytes(), 1)
	// A result name can collide with another report or its generated query type.
	// Catch duplicate declarations before replacing a working package.
	start := len(source)
	source = append(source, methods.Bytes()...)
	fset := token.NewFileSet()
	generated, err := parser.ParseFile(fset, "queries_gen.go", source, parser.DeclarationErrors)
	if err != nil {
		return nil, fmt.Errorf("check SQL file and statement names: %w", err)
	}
	if app != nil {
		if err := checkSQLNames(app, generated, fset.File(generated.Pos()).Pos(start)); err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
	}
	return format.Source(source)
}

// checkSQLNames catches conflicts that parsing queries_gen.go alone misses.
// Methods share a namespace through receiver aliases and pointer receivers.
func checkSQLNames(app, generated *ast.File, start token.Pos) error {
	aliases := make(map[string]*ast.TypeSpec)
	imports := make(map[string]bool)
	for _, decl := range app.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range group.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if s.Assign.IsValid() {
					aliases[s.Name.Name] = s
				}
			case *ast.ImportSpec:
				if s.Name != nil {
					imports[s.Name.Name] = true
				}
			}
		}
	}

	methods := make(map[string]bool)
	for _, file := range []*ast.File{app, generated} {
		for _, decl := range file.Decls {
			fromSQL := file == generated && decl.Pos() >= start
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv.NumFields() != 1 {
					continue
				}
				base, _, _ := scalarBase(d.Recv.List[0].Type, aliases)
				name := localName(base) + "." + d.Name.Name
				if fromSQL && methods[name] {
					return fmt.Errorf("generated SQL method %s already exists", name)
				}
				methods[name] = true
			case *ast.GenDecl:
				if !fromSQL || d.Tok != token.TYPE {
					continue
				}
				for _, spec := range d.Specs {
					name := spec.(*ast.TypeSpec).Name.Name
					if imports[name] || packageNameUsed(app, name) {
						return fmt.Errorf("generated SQL type %s conflicts with an application declaration", name)
					}
				}
			}
		}
	}
	return nil
}

// analyzeSQL asks sqlc to resolve nullability and binding order after expanding embed macros.
func analyzeSQL(dialect, schema, name string, data []byte) ([]sqlStatement, error) {
	stmts, err := compileSQL(dialect, schema, name, data)
	if err != nil {
		return nil, err
	}
	for i := range stmts {
		s := &stmts[i]
		if !slices.ContainsFunc(s.Columns, func(c sqlColumn) bool { return c.Embed.Name != "" }) {
			continue
		}
		flat, err := compileSQL(dialect, schema, name, []byte("-- name: Expanded "+s.Cmd+"\n"+s.Text+";"))
		if err != nil {
			return nil, fmt.Errorf("%s: expanded columns: %w", s.Name, err)
		}
		cols := flat[0].Columns
		offset := 0
		for j := range s.Columns {
			c := &s.Columns[j]
			if c.Embed.Name == "" {
				offset++
				continue
			}
			count := s.tables[c.Embed.Name]
			if count == 0 || offset+count > len(cols) {
				return nil, fmt.Errorf("%s: missing embed metadata for %s", s.Name, c.Embed.Name)
			}
			c.Expanded = cols[offset : offset+count]
			offset += count
		}
		if offset != len(cols) {
			return nil, fmt.Errorf("%s: inconsistent expanded query width", s.Name)
		}
	}
	return stmts, nil
}

// compileSQL keeps sqlc temporary files separate from application sources.
func compileSQL(dialect, schema, name string, data []byte) ([]sqlStatement, error) {
	dir, err := os.MkdirTemp("", "ormgen-sql-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if dialect == "postgres" {
		dialect = "postgresql"
	}
	// A declared table can itself be named _schema, even on case-insensitive filesystems.
	schemaFile := "_schema.sql"
	if strings.EqualFold(name, schemaFile) {
		schemaFile = "_catalog.sql"
	}
	config := fmt.Sprintf(`{"version":"2","sql":[{"engine":%q,"schema":%q,"queries":%q,"gen":{"json":{"out":"out"}}}]}`, dialect, schemaFile, name)
	for file, body := range map[string][]byte{"sqlc.json": []byte(config), schemaFile: []byte(schema), name: data} {
		if err := os.WriteFile(filepath.Join(dir, file), body, 0600); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command("sqlc", "generate", "-f", "sqlc.json")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sqlc generate: %w\n%s", err, output)
	}
	out, err := os.ReadFile(filepath.Join(dir, "out", "codegen_request.json"))
	if err != nil {
		return nil, err
	}
	var request struct {
		Queries []sqlStatement
		Catalog struct {
			Schemas []struct {
				Name   string
				Tables []struct {
					Rel     struct{ Name string }
					Columns []json.RawMessage
				}
			}
		}
	}
	if err := json.Unmarshal(out, &request); err != nil {
		return nil, err
	}
	if len(request.Queries) == 0 {
		return nil, fmt.Errorf("no queries found")
	}
	widths := map[string]int{}
	for _, ns := range request.Catalog.Schemas {
		if ns.Name == "pg_catalog" || ns.Name == "information_schema" {
			continue
		}
		for _, t := range ns.Tables {
			widths[t.Rel.Name] = len(t.Columns)
		}
	}
	for i := range request.Queries {
		request.Queries[i].tables = widths
	}
	return request.Queries, nil
}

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

// completeModel requires an exact match in binding order, including table provenance.
func (s sqlStatement) completeModel(m model) bool {
	fields := m.scanFields()
	if len(s.Columns) != len(fields) {
		return false
	}
	for i, c := range s.Columns {
		if c.Table.Name != m.SQL || c.Original != fields[i].SQL || c.Name != c.Original {
			return false
		}
	}
	return true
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
		if !flat.completeModel(m) {
			return model{}, false, fmt.Errorf("sqlc.embed(%s) requires the mapped columns in schema order", m.SQL)
		}
		for i, f := range m.scanFields() {
			if !c.Expanded[i].NotNull && (f.Name == m.KeyName() || containsKeyPart(m, f.Name)) {
				return m, true, nil
			}
		}
		return m, false, nil
	}
	return model{}, false, fmt.Errorf("sqlc.embed(%s) requires a keyed model in this package", c.Embed.Name)
}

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

// render attaches each statement to the query for its owning file.
func (s sqlStatement) render(out *sqlMethods, m model, file, dialect string, models []model) error {
	one := s.Cmd == ":one"
	execOnly := s.Cmd == ":exec" || s.Cmd == ":execrows"
	if len(strings.Fields(s.Text)) == 0 {
		return fmt.Errorf("empty SQL statement")
	}
	verb := strings.ToUpper(strings.Fields(s.Text)[0])
	mutation := verb == "UPDATE" || verb == "DELETE" || verb == "INSERT"
	if execOnly {
		if (!mutation && verb != "WITH") || len(s.Columns) != 0 {
			return fmt.Errorf("expected INSERT, UPDATE or DELETE without returned columns")
		}
	} else if (!one && s.Cmd != ":many") || (verb != "SELECT" && verb != "WITH" && !mutation) || len(s.Columns) == 0 {
		return fmt.Errorf("expected :one, :many, :exec or :execrows with matching result columns")
	}
	if !token.IsExported(s.Name) || !token.IsIdentifier(s.Name) {
		return fmt.Errorf("expected an exported method name")
	}
	// Do not shadow an existing method promoted from the ORM builder.
	const reserved = " Bound Query Add All AllAfter AllWithCount AtVersion Batches ByID CompareAndSwap Count Debug Defaults Delete DeleteRecord DeleteWhere Each Edit Exists Filter FindOrCreate First ForUpdate GroupBy InnerJoinAs Insert InsertMany InsertManyWithoutIDs InsertOrIgnore InsertRelated InsertReturning InsertWithDefaults Inspect Join LeftJoinAs Limit Load MySQLBatchConflicts NoWait Offset OnConflict OnlyDeleted OrderBy OrderByDesc PageAfter Report Restore Save Select SkipLocked Sort Update UpdateByID UpdateColumn UpdateEach UpdateOne Upsert UpsertMany Where WhereAny WhereHas WhereHasAtLeast WhereID WhereIDs WhereIn WhereMissing WhereNot WhereNotIn With "
	if (m.SQL != "" && strings.Contains(reserved, " "+s.Name+" ")) || s.Name == "SQLGroup" || s.Name == m.Name+"Query" {
		return fmt.Errorf("method already exists on %sQuery", m.Name)
	}
	for _, link := range m.QueryLinks {
		if s.Name == "With"+link.Field() || s.Name == "Edit"+link.Field() {
			return fmt.Errorf("method conflicts with relationship %s", link.Field())
		}
	}
	result := m.Name
	full := m.SQL != "" && s.completeModel(m)
	// WITH can contain writes. Never turn a potential mutation into a lazy read.
	read := m.SQL != "" && verb == "SELECT"

	var bind strings.Builder
	size := 0
	if !full && !execOnly {
		result += s.Name
		fmt.Fprintf(out, "\n// %s contains the columns returned by %s.\ntype %s struct {\n", result, s.Name, result)
		seen := map[string]bool{}
		for i, c := range s.Columns {
			field := goName(c.Name)
			if c.Embed.Name != "" {
				embedded, optional, err := c.embeddedModel(models)
				if err != nil {
					return err
				}
				field = embedded.Name
				if seen[field] {
					return fmt.Errorf("duplicate embedded model %s", field)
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
				return fmt.Errorf("give column %d a distinct SQL alias", i+1)
			}
			seen[field] = true
			if owner, typ := c.storedField(models); owner != "" {
				fmt.Fprintln(out, field, typ)
				fmt.Fprintf(&bind, "d.Stored(&ormMapping%s, %q, &row.%s)\n", owner, c.Original, field)
				continue
			}
			t, err := c.scalar()
			if err != nil {
				return err
			}
			fmt.Fprintln(out, field, t)
			fmt.Fprintf(&bind, "d.Field(&row.%s)\n", field)
		}
		fmt.Fprintln(out, "}")
	}
	ret := result
	if !one {
		ret = "[]" + result
	}
	var params, inputs []string
	var args strings.Builder
	var fields, types []string
	named := len(s.Params) > 2
	for i, p := range s.Params {
		if err := p.checkSlot(dialect, i+1); err != nil {
			return err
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
				return err
			}
		} else if !mutation {
			return fmt.Errorf("stored field %s cannot be used as a query parameter", p.Column.Original)
		}
		field := goName(p.Column.Name)
		if !token.IsIdentifier(field) || !token.IsExported(field) || slices.Contains(fields, field) {
			return fmt.Errorf("use distinct sqlc.arg names for ambiguous parameters")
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
	source, oneExpr := "q.Query", fmt.Sprint(one)
	if read {
		s.readMethod(out, m, file, result, params, inputs, capture.String())
		source = "q.source"
		if !one {
			oneExpr = "one"
		}
	} else {
		params = append([]string{"ctx context.Context"}, params...)
		fmt.Fprintf(out, "\n// %s runs the statement in %s on the current session.\nfunc (q %sQuery) %s(%s", s.Name, file, m.Name, s.Name, strings.Join(params, ", "))
		switch s.Cmd {
		case ":exec":
			fmt.Fprintln(out, ") error {")
		case ":execrows":
			fmt.Fprintln(out, ") (int64,error) {")
		default:
			fmt.Fprintf(out, ") (%s, error) {\n", ret)
		}
	}
	fmt.Fprintf(out, "statement:=orm.SQLStatement{Dialect:%q,Text:%q,Write:%t,One:%s", dialect, strings.TrimSpace(s.Text), verb != "SELECT", oneExpr)
	switch {
	case m.SQL == "":
		fmt.Fprintln(out, ",DB:q.db}")
		for _, v := range s.variants {
			fmt.Fprintf(out, "statement.UseDialect(%q,%q)\n", v.dialect, v.text)
		}
	case full:
		fmt.Fprintln(out, "}")
	default:
		fmt.Fprintf(out, "}.Bind(%s)\n", source)
	}
	if execOnly {
		if s.Cmd == ":exec" {
			fmt.Fprintf(out, "_,err:=statement.Exec(ctx%s)\nreturn err\n}\n", args.String())
		} else {
			fmt.Fprintf(out, "return statement.Exec(ctx%s)\n}\n", args.String())
		}
		return nil
	}
	fmt.Fprint(out, "return ")
	if one {
		fmt.Fprint(out, "statement.First(")
	}
	if full {
		fmt.Fprintf(out, "statement.Models(ctx,%s%s)", source, args.String())
	} else {
		fmt.Fprintf(out, "statement.Projection(ctx,%d,func(row *%s,d *orm.SQLRow){\n%s}%s)", size, result, bind.String(), args.String())
	}
	if one {
		fmt.Fprint(out, ")")
	}
	fmt.Fprintln(out, "\n}")
	return nil
}

// sqlSlicesName avoids package declarations and imports that the generated
// file may need for model field types. SQL argument names never start with _.
func sqlSlicesName(app *ast.File) string {
	name := "slices"
	if app == nil {
		return name
	}
	for packageNameUsed(app, name) || slices.ContainsFunc(app.Imports, func(spec *ast.ImportSpec) bool {
		path, _ := strconv.Unquote(spec.Path.Value)
		return path != "slices" && importName(spec, path) == name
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

// readMethod keeps the inputs on a value so building a read needs neither a
// closure nor an open connection. A :one statement cannot be used with All.
func (s sqlStatement) readMethod(out *sqlMethods, m model, file, result string, params, inputs []string, capture string) {
	query := m.Name + s.Name + "Query"
	fmt.Fprintf(out, "\n// %s binds the inputs to %s without executing SQL.\ntype %s struct {\nsource orm.Query[%s]\n", query, s.Name, query, m.Name)
	for _, param := range params {
		fmt.Fprintln(out, param)
	}
	fmt.Fprintln(out, "}")
	fmt.Fprintf(out, "\n// %s builds the query in %s for the current session.\nfunc (q %sQuery) %s(%s) %s {\n", s.Name, file, m.Name, s.Name, strings.Join(params, ", "), query)
	out.WriteString(capture)
	fmt.Fprintf(out, "return %s{source:q.Query", query)
	for _, name := range inputs {
		fmt.Fprintf(out, ",%s:%s", name, name)
	}
	fmt.Fprintln(out, "}\n}")
	fmt.Fprintf(out, "\n// First reads one row or returns sql.ErrNoRows if none match.\nfunc (q %s) First(ctx context.Context) (%s,error) {\n", query, result)
	if s.Cmd == ":one" {
		return
	}
	fmt.Fprintln(out, "return orm.SQLStatement{}.First(q.rows(ctx,true))\n}")
	fmt.Fprintf(out, "\n// All reads every row in the order specified by the SQL.\nfunc (q %s) All(ctx context.Context) ([]%s,error) { return q.rows(ctx,false) }\n", query, result)
	fmt.Fprintf(out, "\n// rows shares the mapped scan between First and All.\nfunc (q %s) rows(ctx context.Context, one bool) ([]%s,error) {\n", query, result)
}
