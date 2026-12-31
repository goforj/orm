package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// sqlColumn captures the subset of sqlc metadata needed to bind generated methods.
type sqlColumn struct {
	Name        string
	Original    string `json:"original_name"`
	Length      int
	NotNull     bool `json:"not_null"`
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
	adjustedResult  bool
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

// sqlMethods records the imports and generator features required by a package.
type sqlMethods struct {
	bytes.Buffer
	app              *ast.File
	imports          map[string]string
	requiresModelSQL bool
	dateArgument     string
	extraImports     strings.Builder
	warnings         io.Writer
	embedMappings    map[string]string
}

// addNamedSQL leaves standalone sqlc files alone unless their author opts in.
func addNamedSQL(db *catalog, dir string, app *ast.File, models []model, source []byte, warnings io.Writer) ([]byte, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	pkg := app.Name.Name
	methods := sqlMethods{app: app, warnings: warnings}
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
		if !group {
			if (!modelBacked && !tableBacked) || !bytes.Contains(data, []byte("-- name:")) {
				continue
			}
			if !modelBacked {
				methods.requiresModelSQL = true
				owner = tableOwner
				m, modelBacked = owners[owner]
			}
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
			if err := methods.modelImports(source); err != nil {
				return nil, fmt.Errorf("%s: %w", dir, err)
			}
			schema, err = db.sqlSchema()
			if err != nil {
				return nil, err
			}
		}
		if group {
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
		stmts, err := m.analyzeFile(db.dialect, schema, name, data, models)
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
			variants, err := m.analyzeFile(other.dialect, variantSchemas[other.dialect], name, data, models)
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
	if methods.requiresModelSQL {
		source = bytes.Replace(source, []byte(syncHeader), []byte(modelSQLHeader), 1)
	}
	source = bytes.Replace(source, header, append(header, methods.extraImports.String()...), 1)
	// A result name can collide with another report or its generated query type.
	// Catch duplicate declarations before replacing a working package.
	start := len(source)
	source = append(source, methods.Bytes()...)
	fset := token.NewFileSet()
	generated, err := parser.ParseFile(fset, "queries_gen.go", source, parser.DeclarationErrors)
	if err != nil {
		return nil, fmt.Errorf("check SQL file and statement names: %w", err)
	}
	if err := checkSQLNames(app, generated, fset.File(generated.Pos()).Pos(start)); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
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
				path, _ := strconv.Unquote(s.Path.Value)
				imports[importName(s, path)] = true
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
					typ := spec.(*ast.TypeSpec)
					name := typ.Name.Name
					if imports[name] || packageNameUsed(app, name) {
						return fmt.Errorf("generated SQL type %s conflicts with an application declaration", name)
					}
					if err := checkSQLFields(typ, methods); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// checkSQLFields keeps a new result column or input from replacing a working
// binding with a struct that conflicts with an application method.
func checkSQLFields(typ *ast.TypeSpec, methods map[string]bool) error {
	record, ok := typ.Type.(*ast.StructType)
	if !ok {
		return nil
	}
	for _, field := range record.Fields.List {
		names := field.Names
		if len(names) == 0 {
			// A standalone query embeds orm.SQLGroup[T], which also reserves SQLGroup.
			base, _, _ := scalarBase(field.Type, nil)
			if sel, ok := base.(*ast.SelectorExpr); ok {
				names = []*ast.Ident{sel.Sel}
			}
		}
		for _, id := range names {
			name := typ.Name.Name + "." + id.Name
			if methods[name] {
				return fmt.Errorf("generated SQL field %s conflicts with an existing method", name)
			}
		}
	}
	return nil
}

// analyzeFile resolves each dialect's projection before comparing driver signatures.
func (m model) analyzeFile(dialect, schema, name string, data []byte, models []model) ([]sqlStatement, error) {
	stmts, err := analyzeSQL(dialect, schema, name, data)
	if err != nil {
		return nil, err
	}
	for i := range stmts {
		stmt := &stmts[i]
		// Complete records go through the stricter single-source and key checks.
		if _, complete := stmt.matchModel(m); complete || len(stmt.Columns) == 0 {
			continue
		}
		if err := stmt.resolveSet(dialect, schema, name, models); err != nil {
			return nil, fmt.Errorf("%s: %w", stmt.Name, err)
		}
	}
	return stmts, nil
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
			if err := s.resolveProjection(dialect); err != nil {
				return nil, fmt.Errorf("%s: %w", s.Name, err)
			}
			continue
		}
		flat, err := compileSQL(dialect, schema, name, []byte("-- name: Expanded "+s.Cmd+"\n"+s.Text+";"))
		if err != nil {
			return nil, fmt.Errorf("%s: expanded columns: %w", s.Name, err)
		}
		if err := flat[0].resolveProjection(dialect); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		cols := flat[0].Columns
		s.adjustedResult = flat[0].adjustedResult
		tokens := outerSQL(dialect, s.Text)
		offset := 0
		for j := range s.Columns {
			c := &s.Columns[j]
			if c.Embed.Name == "" {
				if s.adjustedResult && offset < len(cols) {
					c.NotNull = c.NotNull && cols[offset].NotNull
					if c.Type.Name == "any" {
						c.Type = cols[offset].Type
					}
				}
				offset++
				continue
			}
			count := s.tables[c.Embed.Name]
			if count == 0 || offset+count > len(cols) {
				return nil, fmt.Errorf("%s: missing embed metadata for %s", s.Name, c.Embed.Name)
			}
			c.Expanded = cols[offset : offset+count]
			selection := modelSelection{
				dialect: dialect, table: c.Embed.Name, columns: c.Expanded, offset: offset,
				required: slices.ContainsFunc(c.Expanded, func(c sqlColumn) bool { return c.NotNull }),
			}
			if _, ok := selection.source(tokens); !ok {
				return nil, fmt.Errorf("%s: cannot trace sqlc.embed to one row of %s. Select individual columns with distinct aliases for a projection", s.Name, c.Embed.Name)
			}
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
