package main

import (
	"bytes"
	"database/sql"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jinzhu/inflection"
	"goforj.dev/sqlite"
)

// schemaCommandWithOutput leaves stdout available for machine-readable diffs.
func schemaCommandWithOutput(command string, args []string, out, diagnostics io.Writer) error {
	set := flag.NewFlagSet(command, flag.ContinueOnError)
	set.SetOutput(diagnostics)
	set.Usage = func() {
		fmt.Fprintf(set.Output(), "Usage: ormgen %s [options]\n", command)
		fmt.Fprintln(set.Output(), "Set ORM_DATABASE to the database with your migrations applied.")
		if command == "sync" {
			fmt.Fprintln(set.Output(), "For standalone reports use -native -driver sqlite,mysql with ORM_DATABASE_SQLITE and ORM_DATABASE_MYSQL.")
		}
		set.PrintDefaults()
	}
	root := set.String("dir", ".", "module or package directory")
	dialect := set.String("driver", "sqlite", "sqlite, postgres, or mysql")
	table := set.String("table", "", "database table to scaffold (make:model only)")
	name := set.String("name", "", "override the inferred Go model name (make:model only)")
	var queries, diff, appendOnly, keyless bool
	if command == "make:model" {
		set.BoolVar(&keyless, "keyless", false, "generate reads, inserts and filtered cleanup for a table without a primary key")
		set.BoolVar(&appendOnly, "append-only", false, "generate reads and inserts for a table without a primary key")
	}
	output := syncOutput{warnings: diagnostics}
	if command == "sync" {
		set.BoolVar(&diff, "diff", false, "preview changes with Git without writing them")
		set.BoolVar(&output.check, "check", false, "report generated files that would change without writing them")
		set.BoolVar(&output.native, "native", false, "generate database/sql model queries without GORM imports")
		set.BoolVar(&queries, "model-queries", false, "generate GORM model queries for new packages")
		set.BoolVar(&output.store, "store", false, "use legacy store generation for new packages")
	}
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(set.Args(), " "))
	}
	if keyless && appendOnly {
		return fmt.Errorf("choose either -keyless or -append-only")
	}
	if output.store && (queries || output.native) {
		return fmt.Errorf("-store cannot be combined with -native or -model-queries")
	}
	drivers := strings.Split(*dialect, ",")
	if len(drivers) > 1 && !output.native {
		return fmt.Errorf("multiple drivers require sync -native on a standalone report package")
	}
	var db *catalog
	for i, name := range drivers {
		if slices.Contains(drivers[:i], name) {
			return fmt.Errorf("duplicate driver %q", name)
		}
		key := "ORM_DATABASE"
		if len(drivers) > 1 {
			key += "_" + strings.ToUpper(name)
		}
		pool, err := openSchema(name, key)
		if err != nil {
			return err
		}
		defer pool.Close()
		current := &catalog{query: pool.Query, dialect: name}
		if db == nil {
			db = current
		} else {
			db.variants = append(db.variants, current)
		}
	}
	if command == "make:model" {
		mode := ""
		if appendOnly {
			mode = "append-only"
		} else if keyless {
			mode = "keyless"
		}
		return scaffoldModel(db, *root, *table, *name, mode)
	}
	if diff {
		output.patch = out
	}
	return runSync(db, *root, queries, output)
}

// openSchema checks each migrated database before sync plans any changes.
func openSchema(dialect, key string) (*sql.DB, error) {
	dsn := os.Getenv(key)
	if dsn == "" {
		return nil, fmt.Errorf("set %s to the SQLite file, PostgreSQL DSN, or MySQL DSN", key)
	}
	var driver string
	switch dialect {
	case "sqlite":
		driver = sqlite.DriverName
		info, err := os.Stat(dsn)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected a SQLite file")
		}
	case "mysql":
		driver = "mysql"
	case "postgres":
		driver = "pgx"
	default:
		return nil, fmt.Errorf("unknown driver %q", dialect)
	}
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// textKeyColumn restricts string identities to columns with text or UUID equality semantics.
func textKeyColumn(col catalogColumn) bool {
	switch col.baseType() {
	case "UUID", "TINYTEXT", "MEDIUMTEXT", "LONGTEXT", "TEXT", "VARCHAR", "CHAR", "CHARACTER VARYING":
		return true
	}
	return false
}

// scalarType gives scaffolding and newly declared relationship columns the same Go representation.
func scalarType(col catalogColumn) (string, error) {
	typ := ""
	switch col.baseType() {
	case "TINYINT", "MEDIUMINT", "SMALLINT", "INT", "INTEGER", "BIGINT", "INT2", "INT4", "INT8":
		typ = "int64"
	case "DECIMAL", "NUMERIC", "JSON", "JSONB", "UUID", "TINYTEXT", "MEDIUMTEXT", "LONGTEXT", "TEXT", "VARCHAR", "CHAR", "CHARACTER VARYING":
		typ = "string"
	case "BINARY", "VARBINARY", "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BYTEA":
		// A nil byte slice represents SQL NULL and an empty slice represents an empty value.
		return "[]byte", nil
	case "DATE", "TIMESTAMP", "TIMESTAMPTZ", "DATETIME", "TIMESTAMP WITHOUT TIME ZONE", "TIMESTAMP WITH TIME ZONE":
		typ = "time.Time"
	case "BOOL", "BOOLEAN":
		typ = "bool"
	case "FLOAT4", "FLOAT8", "REAL", "DOUBLE PRECISION":
		typ = "float64"
	default:
		return "", fmt.Errorf("unsupported type %s for column %s", col.typ, col.name)
	}
	if col.nullable {
		typ = "*" + typ
	}
	return typ, nil
}

// scaffoldModel records explicit consent before generating a model without an identity.
func scaffoldModel(db *catalog, dir, table, name, mode string) error {
	if !identifier.MatchString(table) {
		return fmt.Errorf("invalid table name %q", table)
	}
	if name == "" {
		name = goName(inflection.Singular(table))
	}
	if !token.IsIdentifier(name) || !ast.IsExported(name) {
		return fmt.Errorf("invalid model name %q", name)
	}
	cols, err := db.columns(table)
	if err != nil {
		return err
	}
	keys, err := primaryColumns(db, table)
	if err != nil {
		return err
	}
	directive := ""
	if mode != "" {
		if len(keys) != 0 {
			return fmt.Errorf("%s has a primary key, omit -%s", table, mode)
		}
		directive = "//orm:" + mode + "\n"
	} else if len(keys) == 0 {
		return fmt.Errorf("%s needs a single primary key or -append-only or -keyless", table)
	}
	var body strings.Builder
	importTime := ""
	fieldNames := map[string]string{}
	for _, col := range cols {
		typ, err := scalarType(col)
		if err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		if strings.TrimPrefix(typ, "*") == "time.Time" {
			importTime = "import \"time\"\n\n"
		}
		fieldName := goName(col.name)
		if !ast.IsExported(fieldName) || !token.IsIdentifier(fieldName) {
			return fmt.Errorf("unsupported Go field name for %s.%s", table, col.name)
		}
		if slices.Contains(keys, col.name) {
			if len(keys) == 1 {
				fieldName = "ID"
			}
			typ = strings.TrimPrefix(typ, "*")
			if !textKeyColumn(col) && typ != "int64" && !(len(keys) > 1 && col.baseType() == "DATE") {
				return fmt.Errorf("%s needs an integer or string primary key", table)
			}
		} else if len(keys) == 1 && fieldName == "ID" {
			return fmt.Errorf("%s.id conflicts with the model ID for %s", table, keys[0])
		}
		if fieldName == "TableName" {
			return fmt.Errorf("%s.%s conflicts with the TableName method. Declare a model with a different field name and //orm:column %s", table, col.name, col.name)
		}
		if prev, ok := fieldNames[fieldName]; ok {
			return fmt.Errorf("%s.%s and %s.%s both map to %s. Declare distinct fields with //orm:column overrides", table, prev, table, col.name, fieldName)
		}
		fieldNames[fieldName] = col.name
		fmt.Fprintf(&body, "%s %s", fieldName, typ)
		if strings.ToLower(wordBoundary.ReplaceAllString(fieldName, "${1}_${2}")) != col.name {
			if !identifier.MatchString(col.name) {
				return fmt.Errorf("unsupported column %s.%s", table, col.name)
			}
			fmt.Fprintf(&body, " //orm:column %s", col.name)
		}
		body.WriteByte('\n')
	}
	if !identifier.MatchString(filepath.Base(filepath.Clean(dir))) && dir != "." {
		return fmt.Errorf("invalid package directory")
	}
	// Native selectors must not shadow an application column named Columns.
	if _, conflict := fieldNames["Columns"]; !conflict && mode != "keyless" {
		directive += "//orm:columns\n"
	}
	pkg := filepath.Base(filepath.Clean(dir))
	if abs, err := filepath.Abs(dir); err == nil {
		pkg = filepath.Base(abs)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		pkg = f.Name.Name
		break
	}
	data, err := format.Source([]byte(fmt.Sprintf("package %s\n\n%s// %s maps one row of %s.\n%stype %s struct {\n%s}\n\n// TableName identifies the database table for generation.\nfunc (%s) TableName() string {return %q}\n", pkg, importTime, name, table, directive, name, body.String(), name, table)))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(dir, strings.ToLower(wordBoundary.ReplaceAllString(name, "${1}_${2}"))+".go"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// modelSite records the exact byte range owned by the generator within a struct.
type modelSite struct {
	path       string
	start, end int
	inline     bool
}

// packageSource keeps original bytes so sync can preserve every handwritten declaration.
type packageSource struct {
	storage            []storageRule
	nativeDeclarations bool
	legacyImports      bool
	name               string
	file               *ast.File
	fset               *token.FileSet
	names, cols        optionList
	sites              map[string]modelSite
	declarations       []modelDeclaration
	inlineFiles        map[string]bool
	extraFiles         []*ast.File
	input              map[string][]byte
}

// tableMethod recognizes GORM's ordinary literal TableName method without executing application code.
func tableMethod(fn *ast.FuncDecl) (string, string) {
	if fn.Name.Name != "TableName" || fn.Recv == nil || fn.Type.Params.NumFields() != 0 || fn.Type.Results.NumFields() != 1 {
		return "", ""
	}
	if result, ok := fn.Type.Results.List[0].Type.(*ast.Ident); !ok || result.Name != "string" {
		return "", ""
	}
	rt := fn.Recv.List[0].Type
	if ptr, ok := rt.(*ast.StarExpr); ok {
		rt = ptr.X
	}
	name, ok := rt.(*ast.Ident)
	if !ok {
		return "", ""
	}
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return name.Name, ""
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return name.Name, ""
	}
	value, ok := ret.Results[0].(*ast.BasicLit)
	if !ok || value.Kind != token.STRING {
		return name.Name, ""
	}
	table, err := strconv.Unquote(value.Value)
	if err != nil || !identifier.MatchString(table) {
		return name.Name, ""
	}
	return name.Name, table
}

// checkTableBindings prevents cleanup when discovery can no longer see a previously bound model.
func checkTableBindings(dir, pkg, reason string, names ...string) error {
	if len(names) == 0 {
		return nil
	}
	for _, file := range []string{"queries_gen.go", "store_gen.go"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !isSyncBinding(data) {
			continue
		}
		header, err := parser.ParseFile(token.NewFileSet(), file, data, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		if header.Name.Name != pkg {
			continue
		}
		for _, name := range names {
			if bytes.Contains(data, []byte("func ("+name+") Query(")) || bytes.Contains(data, []byte("type "+name+"Table struct")) {
				return fmt.Errorf("%s%s", name, reason)
			}
		}
	}
	return nil
}

const blockStart = "//orm:begin relationships"
const blockEnd = "//orm:end relationships"

// syncHeader distinguishes stores owned by schema discovery from offline generation.
const syncHeader = "// Code generated by ormgen. DO NOT EDIT.\n// ormgen: schema sync\n"

// modelSQLHeader prevents older generators from dropping table-named SQL files
// or replacing deferred reads with methods that execute immediately.
const modelSQLHeader = "// Code generated by ormgen. DO NOT EDIT.\n// ormgen: schema sync (model SQL v2)\n"

// isSyncBinding accepts both generations without claiming offline or user files.
func isSyncBinding(data []byte) bool {
	return bytes.HasPrefix(data, []byte(syncHeader)) || bytes.HasPrefix(data, []byte(modelSQLHeader))
}

// fieldBlock matches only complete generated lines inside the model currently being inspected.
var fieldBlock = regexp.MustCompile(`(?ms)^[\t ]*//orm:begin relationships[\t ]*\r?\n.*?^[\t ]*//orm:end relationships[\t ]*\r?\n`)

// readPackage discovers model mappings and removes only previously generated fields from the analysis AST.
func readPackage(dir string) (*packageSource, error) {
	fset := token.NewFileSet()
	var excluded []string
	var matchErr error
	packages, err := parser.ParseDir(fset, dir, func(info fs.FileInfo) bool {
		n := info.Name()
		if n == "store_gen.go" || n == "queries_gen.go" || strings.HasPrefix(n, "_") || strings.HasPrefix(n, ".") || matchErr != nil {
			return false
		}
		if !strings.HasSuffix(n, "_test.go") {
			var active bool
			active, matchErr = build.Default.MatchFile(dir, n)
			if active || matchErr != nil {
				return active
			}
		}
		excluded = append(excluded, filepath.Join(dir, n))
		return false
	}, parser.ParseComments)
	if matchErr != nil {
		return nil, matchErr
	}
	if err != nil {
		return nil, err
	}
	p, err := activePackage(dir, fset, packages)
	if err != nil {
		return nil, err
	}
	// A SQL-only package still owns names. Use the directory name until an
	// application file declares the package, even if only tests exist today.
	if p == nil {
		name := filepath.Base(dir)
		p = &packageSource{name: name, file: &ast.File{Name: ast.NewIdent(name)}}
	}
	inactive := make(map[string][]*ast.File)
	for _, path := range excluded {
		test := strings.HasSuffix(path, "_test.go")
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			if test {
				continue
			}
			return nil, err
		}
		if file.Name.Name == p.name {
			p.extraFiles = append(p.extraFiles, file)
		}
		if !test {
			pkg := file.Name.Name
			inactive[pkg] = append(inactive[pkg], file)
		}
	}
	for pkg, files := range inactive {
		names := inactiveModels(files, packages[pkg])
		if p.name == pkg {
			names = slices.DeleteFunc(names, func(name string) bool {
				_, active := p.sites[name]
				return active
			})
		}
		if err := checkTableBindings(dir, pkg, " is excluded by build constraints. Sync with the model active to preserve its bindings", names...); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// inactiveModels requires a TableName method in the same package. A standalone
// type in a build tool can share a name with a model removed from the app.
func inactiveModels(files []*ast.File, active *ast.Package) []string {
	var names []string
	types := make(map[string]bool)
	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if name, _ := tableMethod(d); name != "" {
					names = append(names, name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if t, ok := spec.(*ast.TypeSpec); ok {
						types[t.Name.Name] = true
					}
				}
			}
		}
	}
	if active != nil && len(types) != 0 {
		for _, source := range active.Files {
			for _, decl := range source.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok {
					if name, _ := tableMethod(fn); types[name] {
						names = append(names, name)
					}
				}
			}
		}
	}
	return names
}

// activePackage discovers only declarations compiled together in the current build.
func activePackage(dir string, fset *token.FileSet, packages map[string]*ast.Package) (*packageSource, error) {
	if len(packages) == 0 {
		return nil, nil
	}
	if len(packages) != 1 {
		return nil, fmt.Errorf("multiple packages in %s", dir)
	}
	var pkg *ast.Package
	for _, p := range packages {
		pkg = p
	}
	p := &packageSource{fset: fset, name: pkg.Name, sites: map[string]modelSite{}, input: map[string][]byte{}, inlineFiles: map[string]bool{}}
	var previousImport string
	for path, f := range pkg.Files {
		// go/parser accepts an empty receiver list while an editor is mid-change.
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Recv.NumFields() != 1 {
				return nil, fmt.Errorf("%s: method %s requires exactly one receiver", fset.Position(fn.Pos()), fn.Name.Name)
			}
		}
		storage, err := storageRules(fset, f)
		if err != nil {
			return nil, err
		}
		if len(storage) > 0 {
			p.nativeDeclarations = true
			p.storage = append(p.storage, storage...)
		}
		decls, err := modelDeclarations(fset, f)
		if err != nil {
			return nil, err
		}
		for _, spec := range f.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			switch path {
			case ormImport + "/native", "github.com/goforj/orm/native", "github.com/goforj/orm", "github.com/goforj/orm/gorm":
				previousImport = path
			case compatImport, gormImport:
				p.legacyImports = true
			}
		}
		for _, decl := range decls {
			p.nativeDeclarations = p.nativeDeclarations || decl.native
		}
		p.declarations = append(p.declarations, decls...)
		hasMarker := false
		for _, g := range f.Comments {
			for _, c := range g.List {
				if c.Text == queryBegin || c.Text == queryEnd {
					hasMarker = true
				}
			}
		}
		if !hasMarker {
			continue
		}
		loc := fset.File(f.Pos())
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		region, found, err := queryRegion(f, loc, raw)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		p.inlineFiles[path] = true
		p.input[path] = raw
		kept := f.Decls[:0]
		for _, decl := range f.Decls {
			off := loc.Offset(decl.Pos())
			if off < region.start || off >= region.end {
				kept = append(kept, decl)
			}
		}
		f.Decls = kept
	}
	sort.Slice(p.declarations, func(i, j int) bool {
		a, b := p.declarations[i].pos, p.declarations[j].pos
		if a.Filename == b.Filename {
			return a.Offset < b.Offset
		}
		return a.Filename < b.Filename
	})
	p.file = ast.MergePackageFiles(pkg, 0)
	tables := map[string]string{}
	for _, d := range p.file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			if n, t := tableMethod(fn); n != "" {
				if t == "" {
					if err := checkTableBindings(dir, pkg.Name, ".TableName must return a string literal to keep its generated bindings", n); err != nil {
						return nil, err
					}
					continue
				}
				tables[n] = t
			}
		}
	}
	if len(tables) == 0 && len(p.inlineFiles) == 0 {
		return p, nil
	}
	if previousImport != "" {
		if strings.HasSuffix(previousImport, "/native") {
			return nil, fmt.Errorf("%s: replace %s with %s and update native. references to orm. before sync", dir, previousImport, ormImport)
		}
		return nil, fmt.Errorf("%s: update %s before sync. Use %s for database/sql or %s for GORM", dir, previousImport, ormImport, compatImport)
	}
	for _, d := range p.file.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, sp := range gd.Specs {
			ts, ok := sp.(*ast.TypeSpec)
			if !ok {
				continue
			}
			n := ts.Name.Name
			table, ok := tables[n]
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				return nil, fmt.Errorf("%s must be a struct", n)
			}
			loc := fset.File(st.Pos())
			path := loc.Name()
			raw, ok := p.input[path]
			if !ok {
				var err error
				raw, err = os.ReadFile(path)
				if err != nil {
					return nil, err
				}
				p.input[path] = raw
			}
			a, b := loc.Offset(st.Fields.Opening)+1, loc.Offset(st.Fields.Closing)
			body := raw[a:b]
			site := modelSite{path: path, start: b, end: b}
			block := fieldBlock.FindIndex(body)
			if bytes.Count(body, []byte(blockStart)) != bytes.Count(body, []byte(blockEnd)) || bytes.Count(body, []byte(blockStart)) > 1 || (block == nil && bytes.Contains(body, []byte(blockStart))) {
				return nil, fmt.Errorf("invalid relationship block in %s", path)
			}
			if block != nil {
				site.start, site.end = a+block[0], a+block[1]
			}
			kept := st.Fields.List[:0]
			for _, f := range st.Fields.List {
				pos := loc.Offset(f.Pos())
				if pos >= site.start && pos < site.end {
					continue
				}
				if len(f.Names) == 1 && f.Comment != nil {
					for _, line := range f.Comment.List {
						if col, ok := strings.CutPrefix(line.Text, "//orm:column "); ok {
							p.cols = append(p.cols, n+"."+f.Names[0].Name+"="+strings.TrimSpace(col))
						}
					}
				}
				kept = append(kept, f)
			}
			// The synthetic embedding asks inspect to derive fields from explicit declarations.
			st.Fields.List = append(kept, &ast.Field{Type: ast.NewIdent(n + "Relations")})
			site.inline = site.start == b && b > 0 && raw[b-1] != '\n'
			p.sites[n] = site
			p.names = append(p.names, n+"="+table)
		}
	}
	sort.Strings(p.names)
	return p, nil
}

// change carries an optimistic snapshot for a generated file or model edit.
type change struct {
	path          string
	before, after []byte
	exists        bool
}

// planPackage produces all model edits before any changes are written.
func planPackage(db *catalog, dir string, p *packageSource, known map[string]string, queries bool, options syncOutput) ([]change, error) {
	primary := map[string][]string{}
	if len(db.variants) > 0 {
		return nil, fmt.Errorf("%s: multiple drivers require a standalone report package, use -dir to select one", dir)
	}
	for _, mapping := range p.names {
		_, table, _ := strings.Cut(mapping, "=")
		keys, err := primaryColumns(db, table)
		if err != nil {
			return nil, err
		}
		primary[table] = keys
	}
	storePath := filepath.Join(dir, "store_gen.go")
	queryPath := filepath.Join(dir, "queries_gen.go")
	oldQueries, err := os.ReadFile(queryPath)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	hasQueries := isSyncBinding(oldQueries)
	queries = queries || hasQueries || len(p.declarations) > 0 || len(p.inlineFiles) > 0
	// Older GORM bindings imported the root package too. Only their driver import distinguishes them.
	gormQueries := hasQueries && bytes.Contains(oldQueries, []byte(strconv.Quote(gormImport)))
	_, storeErr := os.Stat(storePath)
	if storeErr != nil && !os.IsNotExist(storeErr) {
		return nil, storeErr
	}
	hasStore := storeErr == nil
	if !options.native && p.nativeDeclarations && (gormQueries || hasStore || len(p.inlineFiles) > 0) {
		return nil, fmt.Errorf("%s: existing GORM bindings use %s for relationships. Change the model import or use -native to migrate", dir, compatImport)
	}
	fresh := !queries && !hasStore && !options.store && !p.legacyImports
	native := options.native || (hasQueries && !gormQueries) || p.nativeDeclarations || fresh
	queries = queries || native
	models, err := inspectCatalog(p.fset, p.file, p.names, p.cols, primary, native, p.storage...)
	if err != nil {
		return nil, err
	}
	for i := range models {
		m := &models[i]
		if err := resolveDeclaredKeys(db, m); err != nil {
			return nil, err
		}
		if m.Keyless {
			continue
		}
		if keys := primary[m.SQL]; len(keys) == 0 || (len(keys) == 1 && keys[0] != m.KeySQL) {
			return nil, fmt.Errorf("%s needs a single primary key mapped to %s", m.SQL, m.KeySQL)
		}
	}
	if !native && slices.ContainsFunc(models, func(m model) bool { return m.Keyless }) {
		return nil, fmt.Errorf("%s: append-only models require native queries", dir)
	}
	if !queries && slices.ContainsFunc(models, func(m model) bool { return len(m.KeyParts) > 0 }) {
		if hasStore {
			return nil, fmt.Errorf("composite models require model queries; run sync -model-queries to migrate %s", dir)
		}
		queries = true
	}
	for i := range models {
		if !native && models[i].TypedColumns {
			// A scaffold can also be synced into an existing GORM package.
			models[i].TypedColumns = false
			if options.warnings != nil {
				fmt.Fprintf(options.warnings, "%s: skipping //orm:columns because selectors require native queries\n", models[i].Name)
			}
		}
		if !native && !models[i].Keyless && len(models[i].KeyParts) == 0 {
			switch models[i].keyBase(models[i].Key) {
			case "int", "int8", "int16", "int32":
				return nil, fmt.Errorf("%s.%s.%s (%s) maps to %s.%s and requires underlying type int64 or string for GORM; assigned integer keys require native queries with -native", p.name, models[i].Name, models[i].KeyName(), models[i].Key, models[i].SQL, models[i].KeySQL)
			}
		}
	}
	if err := inferRelationships(db, models, known, p.declarations); err != nil {
		return nil, err
	}
	for i := range models {
		if err := mapColumnBehavior(db, &models[i], options.warnings); err != nil {
			return nil, err
		}
	}
	if err := applyStorage(models, p.storage, db.dialect); err != nil {
		return nil, err
	}
	if queries {
		occupied := make(map[string]bool)
		for _, m := range models {
			names := []string{m.Name + "Query", "ormMapping" + m.Name}
			if native {
				if !m.Keyless {
					names = append(names, "ormQuery"+m.Name)
				}
				if m.TypedColumns {
					names = append(names, "orm"+m.Name+"Columns")
				}
				for _, link := range m.QueryLinks {
					names = append(names, nativePathName(m, link))
				}
			}
			for _, name := range names {
				occupied[name] = true
				if packageNameUsed(p.file, name) {
					return nil, fmt.Errorf("%s: %s conflicts with the generated query for %s", dir, name, m.Name)
				}
			}
		}
		if native && slices.ContainsFunc(models, func(m model) bool { return m.TypedColumns }) {
			assignSelectors(p.selectorScope(), models, occupied, options.warnings)
		}
		method := "ORMColumns"
		if native {
			method = "Assignments"
		}
		if err := discoverUpdates(p.fset, p.file, models, method); err != nil {
			return nil, err
		}
	}
	type edit struct {
		site modelSite
		data []byte
	}
	edits := map[string][]edit{}
	for i := range models {
		m := &models[i]
		m.GenerateRelations = false
		site := p.sites[m.Name]
		var block bytes.Buffer
		if len(m.Navigations) > 0 {
			var body strings.Builder
			fmt.Fprintf(&body, "package fields\ntype Row struct {\n%s\n", blockStart)
			for _, f := range m.Navigations {
				typ := f.Type
				switch f.Kind {
				case "many":
					typ = "[]" + typ
				case "one":
					typ = "*" + typ
				}
				fmt.Fprintf(&body, "%s %s\n", f.Name, typ)
			}
			fmt.Fprintf(&body, "%s\n}\n", blockEnd)
			formatted, err := format.Source([]byte(body.String()))
			if err != nil {
				return nil, err
			}
			if site.inline {
				block.WriteByte('\n')
			}
			block.Write(fieldBlock.Find(formatted))
		}
		edits[site.path] = append(edits[site.path], edit{site, block.Bytes()})
	}
	var changes []change
	for path := range p.inlineFiles {
		if _, ok := edits[path]; !ok {
			edits[path] = nil
		}
	}
	for path, list := range edits {
		sort.Slice(list, func(i, j int) bool { return list[i].site.start > list[j].site.start })
		orig := p.input[path]
		data := bytes.Clone(orig)
		for _, e := range list {
			data = bytes.Join([][]byte{data[:e.site.start], e.data, data[e.site.end:]}, nil)
		}
		if p.inlineFiles[path] {
			data, err = removeInlineQueries(path, data)
			if err != nil {
				return nil, err
			}
		}
		if _, err := parser.ParseFile(token.NewFileSet(), path, data, 0); err != nil {
			return nil, err
		}
		changes = append(changes, change{path, orig, data, true})
	}
	path, render := storePath, renderStore
	if queries {
		path, render = queryPath, renderQueries
		if native {
			render = renderNative
		}
		oldStore, err := os.ReadFile(storePath)
		if err == nil {
			if !isSyncBinding(oldStore) {
				return nil, fmt.Errorf("schema sync does not own %s", storePath)
			}
			changes = append(changes, change{storePath, oldStore, nil, true})
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	exists := err == nil
	if exists && !isSyncBinding(old) {
		return nil, fmt.Errorf("schema sync does not own %s", path)
	}
	var output []byte
	if len(models) > 0 {
		output, err = render(p.name, models)
		if err != nil {
			return nil, err
		}
		output = bytes.Replace(output, []byte("// Code generated by ormgen. DO NOT EDIT.\n"), []byte(syncHeader), 1)
		if native && queries {
			scope := p.selectorScope()
			output, err = nativeTimeImport(scope, output)
			if err != nil {
				return nil, err
			}
			output, err = addNamedSQL(db, dir, scope, models, output, options.warnings)
			if err != nil {
				return nil, err
			}
		}
	}
	// Install the file that identifies query mode before removing inline bindings.
	// A retry after an interrupted migration then discovers the same mode.
	return append([]change{{path, old, output, exists}}, changes...), nil
}

// syncOutput keeps both read-only modes independent so CI can request a patch on drift.
type syncOutput struct {
	store    bool
	native   bool
	check    bool
	patch    io.Writer
	warnings io.Writer
}

// runSync shares discovery and validation between CI checks and ordinary synchronization.
func runSync(db *catalog, root string, queries bool, output syncOutput) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	var plans []change
	var dirs []string
	packages := map[string]*packageSource{}
	known := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		p, err := readPackage(path)
		if err != nil {
			return err
		}
		if len(p.names) == 0 && len(p.inlineFiles) == 0 {
			group, err := addNamedSQL(db, path, p.selectorScope(), nil, nil, output.warnings)
			if err != nil {
				return err
			}
			if len(group) > 0 {
				target := filepath.Join(path, "queries_gen.go")
				old, err := os.ReadFile(target)
				if err != nil && !os.IsNotExist(err) {
					return err
				}
				if err == nil && !isSyncBinding(old) {
					return fmt.Errorf("schema sync does not own %s", target)
				}
				plans = append(plans, change{target, old, group, err == nil})
				return nil
			}
			for _, filename := range []string{"store_gen.go", "queries_gen.go"} {
				oldPath := filepath.Join(path, filename)
				old, err := os.ReadFile(oldPath)
				if err == nil && isSyncBinding(old) {
					plans = append(plans, change{oldPath, old, nil, true})
				}
				if err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		}
		for _, mapping := range p.names {
			_, table, _ := strings.Cut(mapping, "=")
			if prev := known[table]; prev != "" {
				return fmt.Errorf("duplicate table %s in %s and %s", table, prev, path)
			}
			known[table] = path
		}
		packages[path] = p
		dirs = append(dirs, path)
		return nil
	})
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if output.warnings != nil {
			warnModelHooks(output.warnings, packages[dir])
		}
		changes, err := planPackage(db, dir, packages[dir], known, queries, output)
		if err != nil {
			return err
		}
		plans = append(plans, changes...)
	}
	for _, c := range plans {
		current, err := os.ReadFile(c.path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if c.exists != (err == nil) || !bytes.Equal(current, c.before) {
			return fmt.Errorf("%s changed during generation", c.path)
		}
	}
	plans = slices.DeleteFunc(plans, func(c change) bool { return bytes.Equal(c.before, c.after) })
	if len(plans) == 0 {
		return nil
	}
	if output.patch != nil {
		if err := writeDiff(root, plans, output.patch); err != nil {
			return err
		}
		if !output.check {
			return nil
		}
	}
	var drift []string
	for _, c := range plans {
		if output.check {
			path, err := filepath.Rel(root, c.path)
			if err != nil {
				return err
			}
			drift = append(drift, filepath.ToSlash(path))
			continue
		}
		if err := replaceFile(c); err != nil {
			return err
		}
	}
	if len(drift) > 0 {
		slices.Sort(drift)
		return fmt.Errorf("ormgen: run sync to update:\n%s", strings.Join(drift, "\n"))
	}
	return nil
}

// replaceFile preserves source permissions and installs only complete file contents.
func replaceFile(c change) error {
	if c.after == nil {
		return os.Remove(c.path)
	}
	mode := fs.FileMode(0644)
	if c.exists {
		info, err := os.Stat(c.path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(c.path), ".ormgen-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(c.after)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), c.path)
}

// selectorScope reserves names across builds without adopting inactive or test models.
func (p *packageSource) selectorScope() *ast.File {
	scope := *p.file
	for _, file := range p.extraFiles {
		scope.Decls = append(scope.Decls, file.Decls...)
		scope.Imports = append(scope.Imports, file.Imports...)
	}
	return &scope
}

// assignSelectors leaves application names and existing Columns methods intact on upgrades.
func assignSelectors(file *ast.File, models []model, occupied map[string]bool, warnings io.Writer) {
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		occupied[importName(imp, path)] = true
	}
	counts := make(map[string]int)
	for _, m := range models {
		if len(m.KeyParts) != 0 {
			occupied[m.Key] = true
		}
		if m.TypedColumns {
			counts[inflection.Plural(m.Name)]++
		}
	}
	for i, m := range models {
		if !m.TypedColumns {
			continue
		}
		name := inflection.Plural(m.Name)
		binding := "orm" + m.Name + "Table"
		if counts[name] > 1 || occupied[name] || occupied[binding] || packageNameUsed(file, name) || packageNameUsed(file, binding) {
			if warnings != nil {
				fmt.Fprintf(warnings, "%s: selector name is taken, use %s{}.Columns()\n", name, m.Name)
			}
			continue
		}
		models[i].Selectors = name
	}
}
