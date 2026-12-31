// Package main generates typed Go queries from models and a database schema.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

// optionList collects repeatable model and SQL name overrides.
type optionList []string

// String supplies flag's usage display.
func (o *optionList) String() string { return strings.Join(*o, ",") }

// Set retains declaration order for deterministic output.
func (o *optionList) Set(value string) error { *o = append(*o, value); return nil }

// field describes one supported scalar or relation destination.
type field struct {
	columnType            string
	storageNeedsPointer   bool
	Name, Type, SQL, Kind string
	Mapper                string
	PointerElements       bool
	NotNull               bool
	PointerEncoder        bool
	ValueEncoder          bool
	Imports               map[string]scalarPackage
}

// model describes a generated table and its key type.
type model struct {
	referenceColumns       []string
	storage                map[string]string
	AssignedID             bool
	Native                 bool
	Keyless                bool
	AllowCleanup           bool
	TypedColumns           bool
	Selectors              string // Package selector name, when the application leaves it available.
	KeyParts               []field
	keyBases               map[string]string
	HasRelationships       bool
	HasTableMethods        bool
	GenerateRelations      bool
	Updates                []updateShape
	Navigations            []field
	QueryLinks             []queryLink
	Inferred               []string
	ExplicitKeys           map[string]string
	StoreKeyPositions      map[string]token.Position
	reserved               map[string]bool // Methods and ignored fields still occupy Go names.
	Name, SQL, Key, KeySQL string
	KeyField               string
	Fields                 []field
}

// bindingPackage holds imports shared by all bindings generated into a single Go file.
type bindingPackage struct {
	Package string
	Models  []model
}

// UsesTime reports whether a generated accessor needs the standard time package.
func (p bindingPackage) UsesTime() bool {
	for _, m := range p.Models {
		for _, f := range m.Fields {
			if strings.TrimPrefix(f.Type, "*") == "time.Time" {
				return true
			}
		}
	}
	return false
}

// scalarBase follows aliases without loading the package while its bindings are incomplete.
// A type argument belongs to the caller's scope, even if it shares a name with a parameter.
func scalarBase(expr ast.Expr, aliases map[string]*ast.TypeSpec) (ast.Expr, int, bool) {
	type scope struct {
		params map[string]ast.Expr
		depth  int
	}
	var scopes []scope
	var aliased bool
	pointers, depth := 0, 0
	for {
		expr = ast.Unparen(expr)
		var args []ast.Expr
		switch t := expr.(type) {
		case *ast.StarExpr:
			pointers++
			expr = t.X
			continue
		case *ast.IndexExpr:
			expr, args = t.X, []ast.Expr{t.Index}
		case *ast.IndexListExpr:
			expr, args = t.X, t.Indices
		}
		id, ok := expr.(*ast.Ident)
		if !ok {
			break
		}
		if n := len(scopes); n > 0 {
			if arg := scopes[n-1].params[id.Name]; arg != nil {
				expr, depth, scopes = arg, scopes[n-1].depth, scopes[:n-1]
				continue
			}
		}
		spec := aliases[id.Name]
		if spec == nil {
			break
		}
		// Bound recursive declarations without counting nested uses of the same alias twice.
		if depth == len(aliases) || spec.TypeParams.NumFields() != len(args) {
			return nil, 0, false
		}
		if len(args) > 0 {
			params := make(map[string]ast.Expr, len(args))
			for _, field := range spec.TypeParams.List {
				for _, param := range field.Names {
					params[param.Name], args = args[0], args[1:]
				}
			}
			scopes = append(scopes, scope{params, depth})
		} else {
			scopes = nil
		}
		aliased = true
		depth++
		expr = spec.Type
	}
	return expr, pointers, aliased
}

// scalarImport checks a type in its own source file, including renamed and dot imports.
func scalarImport(fset *token.FileSet, file *ast.File, expr ast.Expr, name string, paths ...string) string {
	qualifier := "."
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return ""
		}
		qualifier, expr = id.Name, sel.Sel
	}
	id, ok := expr.(*ast.Ident)
	if !ok || id.Name != name {
		return ""
	}
	for _, item := range file.Imports {
		if fset.File(item.Pos()) != fset.File(expr.Pos()) {
			continue
		}
		path, _ := strconv.Unquote(item.Path.Value)
		if slices.Contains(paths, path) && qualifier == importName(item, path) {
			return path
		}
	}
	return ""
}

// driverValueMethod distinguishes a pointer encoder from application methods such as Value() (int, bool).
func driverValueMethod(fset *token.FileSet, file *ast.File, fn *ast.FuncDecl, aliases map[string]*ast.TypeSpec) bool {
	if fn.Name.Name != "Value" || fn.Type.Params.NumFields() != 0 || fn.Type.Results.NumFields() != 2 || len(fn.Type.Results.List) != 2 {
		return false
	}
	value, ptrs, _ := scalarBase(fn.Type.Results.List[0].Type, aliases)
	if ptrs != 0 || scalarImport(fset, file, value, "Value", "database/sql/driver") == "" {
		return false
	}
	result, ptrs, _ := scalarBase(fn.Type.Results.List[1].Type, aliases)
	id, ok := result.(*ast.Ident)
	return ptrs == 0 && ok && id.Name == "error"
}

// timestampField checks the marker's declaring import and preserves ordinary time aliases.
func timestampField(fset *token.FileSet, file *ast.File, expr ast.Expr, aliases map[string]*ast.TypeSpec, native bool) string {
	expr, pointers, aliased := scalarBase(expr, aliases)
	if !aliased && pointers <= 1 && scalarImport(fset, file, expr, "Time", "time") != "" {
		return strings.Repeat("*", pointers) + "time.Time"
	}
	path := scalarImport(fset, file, expr, "DeletedAt", gormImport, compatImport, ormImport)
	if native && path == gormImport {
		return "gorm.DeletedAt"
	}
	if path == compatImport || path == ormImport {
		if pointers != 0 {
			return "*orm.DeletedAt"
		}
		return "orm.DeletedAt"
	}
	return ""
}

// fieldNamed looks up a field in the model being generated, before it is written to disk.
func (m *model) fieldNamed(name string) (field, bool) {
	for _, f := range m.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return field{}, false
}

// identifier restricts overrides to unqualified SQL identifiers.
var identifier = regexp.MustCompile("^[A-Za-z_][A-Za-z_0-9]*$")

// wordBoundary splits a Go field name while keeping trailing initialisms together.
var wordBoundary = regexp.MustCompile("([a-z0-9])([A-Z])")

// parseOptions rejects ambiguous or malformed overrides.
func parseOptions(options optionList, allowIgnore bool) (map[string]string, error) {
	result := map[string]string{}
	for _, o := range options {
		k, v, ok := strings.Cut(o, "=")
		valid := identifier.MatchString(v) || (allowIgnore && v == "-")
		if !ok || k == "" || !valid || result[k] != "" {
			return nil, fmt.Errorf("invalid or duplicate mapping %q", o)
		}
		result[k] = v
	}
	return result, nil
}

// relationshipMethod recognizes the model declaration hook without claiming unrelated methods.
func relationshipMethod(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || fn.Name.Name != "Relationships" || fn.Type.Params.NumFields() != 1 || fn.Type.Results.NumFields() != 0 {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	name, ok := ptr.X.(*ast.Ident)
	return ok && name.Name == "Store"
}

// inspect extracts supported fields; unsupported shapes require an explicit design decision.
func inspect(fset *token.FileSet, file *ast.File, names optionList, overrides optionList) ([]model, error) {
	return inspectCatalog(fset, file, names, overrides, nil, false)
}

// modelDirective reads a directive on an individual type without affecting siblings.
func modelDirective(group *ast.GenDecl, spec *ast.TypeSpec, directive string) bool {
	doc := spec.Doc
	if doc == nil && len(group.Specs) == 1 {
		doc = group.Doc
	}
	return doc != nil && slices.ContainsFunc(doc.List, func(c *ast.Comment) bool { return c.Text == directive })
}

// inspectCatalog resolves composite identity fields against mapped Go names after applying overrides.
func inspectCatalog(fset *token.FileSet, file *ast.File, names, overrides optionList, primary map[string][]string, native bool, rules ...storageRule) ([]model, error) {
	storage := make(map[string]bool)
	for _, rule := range rules {
		storage[rule.model+"."+rule.field] = rule.serializer != ""
	}
	tables, err := parseOptions(names, false)
	if err != nil {
		return nil, err
	}
	cols, err := parseOptions(overrides, true)
	if err != nil {
		return nil, err
	}
	appendOnly := map[string]bool{}
	cleanup := map[string]bool{}
	typedColumns := map[string]bool{}
	aliases := map[string]*ast.TypeSpec{}
	localTypes := map[string]*ast.TypeSpec{}
	structs := map[string]*ast.StructType{}
	for _, decl := range file.Decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.TYPE {
			continue
		}
		for _, item := range group.Specs {
			spec := item.(*ast.TypeSpec)
			if len(storage) != 0 {
				localTypes[spec.Name.Name] = spec
			}
			if spec.Assign.IsValid() {
				aliases[spec.Name.Name] = spec
			}
			if st, ok := spec.Type.(*ast.StructType); ok {
				structs[spec.Name.Name] = st
				appendOnly[spec.Name.Name] = modelDirective(group, spec, "//orm:append-only")
				typedColumns[spec.Name.Name] = modelDirective(group, spec, "//orm:columns")
				cleanup[spec.Name.Name] = modelDirective(group, spec, "//orm:keyless")
			}
		}
	}
	declares := map[string]bool{}
	methods := map[string]map[string]bool{}
	pointerEncoders := map[string]bool{}
	valueEncoders := map[string]bool{}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil {
			continue
		}
		rt := ast.Unparen(fn.Recv.List[0].Type)
		encoders := valueEncoders
		if ptr, ok := rt.(*ast.StarExpr); ok {
			rt = ast.Unparen(ptr.X)
			encoders = pointerEncoders
		}
		if driverValueMethod(fset, file, fn, aliases) {
			base, _, _ := scalarBase(rt, aliases)
			if id, ok := base.(*ast.Ident); ok {
				encoders[id.Name] = true
			}
		}
		if name, ok := rt.(*ast.Ident); ok {
			if methods[name.Name] == nil {
				methods[name.Name] = map[string]bool{}
			}
			methods[name.Name][fn.Name.Name] = true
			if relationshipMethod(fn) {
				declares[name.Name] = true
			}
		}
	}
	bases := keyBases(file)
	var out []model
	for _, mapping := range names {
		name, _, _ := strings.Cut(mapping, "=")
		m := model{Native: native, TypedColumns: typedColumns[name] || cleanup[name], keyBases: bases, Name: name, SQL: tables[name], HasRelationships: declares[name], HasTableMethods: len(methods[name+"Table"]) > 0, reserved: methods[name]}
		st := structs[name]
		if st == nil {
			return nil, fmt.Errorf("no struct %s", name)
		}
		if m.reserved == nil {
			m.reserved = make(map[string]bool)
		}
		for _, f := range st.Fields.List {
			if len(f.Names) == 0 {
				if embed, ok := f.Type.(*ast.Ident); ok && embed.Name == name+"Relations" {
					m.GenerateRelations = true
					continue
				}
			}
			if len(f.Names) != 1 {
				return nil, fmt.Errorf("%s requires individually named fields", name)
			}
			n := f.Names[0].Name
			if m.TypedColumns && n == "Columns" {
				return nil, fmt.Errorf("%s.Columns conflicts with //orm:columns", name)
			}
			tag := ""
			if f.Tag != nil {
				raw, err := strconv.Unquote(f.Tag.Value)
				if err != nil {
					return nil, err
				}
				tag = reflect.StructTag(raw).Get("db")
			}
			taggedColumn, _, _ := strings.Cut(tag, ",")
			if !ast.IsExported(n) {
				m.reserved[n] = true
				continue
			}
			col := field{Name: n, SQL: strings.ToLower(wordBoundary.ReplaceAllString(n, "${1}_${2}")), Kind: "scalar"}
			if taggedColumn != "" && taggedColumn != "-" {
				col.SQL = taggedColumn
			}
			if v, ok := cols[name+"."+n]; ok {
				if v == "-" {
					// A joined projection can still need its db tag for a separate SQL reader.
					taggedColumn = "-"
				} else {
					col.SQL = v
				}
				delete(cols, name+"."+n)
			}
			typ := timestampField(fset, file, f.Type, aliases, native)
			serialized, stored := storage[name+"."+n]
			if stored {
				col.storageNeedsPointer = storageNeedsPointer(fset, file, f.Type, localTypes)
			}
			if serialized && typ == "" {
				col.Type, col.Imports, err = scalarExpression(fset, file, f.Type, true)
				if err != nil {
					return nil, fmt.Errorf("%s.%s: %w", name, n, err)
				}
			} else if typ != "" {
				if typ == "gorm.DeletedAt" {
					return nil, fmt.Errorf("%s.%s: replace gorm.DeletedAt with orm.DeletedAt from %s to preserve soft deletion", name, n, ormImport)
				}
				if typ == "*orm.DeletedAt" {
					return nil, fmt.Errorf("%s.%s: use orm.DeletedAt without an extra pointer because it is already nullable", name, n)
				}
				col.Type = typ
				if typ == "orm.DeletedAt" {
					if taggedColumn == "-" {
						return nil, fmt.Errorf("%s.%s: cannot ignore the soft deletion timestamp", name, n)
					}
					for _, existing := range m.Fields {
						if existing.Type == typ {
							return nil, fmt.Errorf("%s has multiple soft deletion timestamps", name)
						}
					}
					col.Mapper = "SoftDeleteField"
				}
			} else {
				base, _, _ := scalarBase(f.Type, aliases)
				if id, ok := base.(*ast.Ident); ok {
					col.ValueEncoder = valueEncoders[id.Name]
					col.PointerEncoder = pointerEncoders[id.Name]
				}
				switch t := f.Type.(type) {
				case *ast.Ident:
					col.Type = t.Name
				case *ast.StarExpr:
					if el, ok := t.X.(*ast.Ident); ok {
						col.Type = "*" + el.Name
						if tables[el.Name] != "" {
							col.Kind, col.Type = "one", el.Name
						}
					}
				case *ast.ArrayType:
					element := t.Elt
					if ptr, ok := element.(*ast.StarExpr); ok {
						element = ptr.X
						col.PointerElements = true
					}
					if el, ok := element.(*ast.Ident); ok && t.Len == nil {
						if !col.PointerElements && (el.Name == "byte" || el.Name == "uint8") {
							col.Type = "[]" + el.Name
						} else if tables[el.Name] != "" {
							col.Kind, col.Type = "many", el.Name
						}
					}
				}
				if col.Type == "" && taggedColumn != "-" {
					if taggedColumn == "" {
						return nil, fmt.Errorf("unsupported %s.%s: custom scalar types require a db tag", name, n)
					}
					col.Type, col.Imports, err = scalarExpression(fset, file, f.Type, false)
					if err != nil {
						return nil, fmt.Errorf("%s.%s: %w", name, n, err)
					}
				}
			}

			if col.Kind == "scalar" && taggedColumn == "-" {
				m.reserved[n] = true
				continue
			}
			if !identifier.MatchString(col.SQL) {
				return nil, fmt.Errorf("%s.%s: invalid db column %q", name, n, col.SQL)
			}
			if (primary == nil && n == "ID") || (len(primary[m.SQL]) == 1 && primary[m.SQL][0] == col.SQL) {
				m.KeyField = n
				if col.Kind != "scalar" {
					return nil, fmt.Errorf("invalid %s.%s", name, n)
				}
				m.Key = col.Type
				m.KeySQL = col.SQL
			}
			m.Fields = append(m.Fields, col)
		}
		if appendOnly[name] && cleanup[name] {
			return nil, fmt.Errorf("%s: choose either //orm:append-only or //orm:keyless", name)
		}
		if appendOnly[name] || cleanup[name] {
			if keys, known := primary[m.SQL]; !known || len(keys) != 0 {
				return nil, fmt.Errorf("%s: keyless binding requires a table without a primary key", name)
			}
			m.Keyless = true
			m.AllowCleanup = cleanup[name]
			m.Key, m.KeySQL = "", ""
			out = append(out, m)
			continue
		}
		if keys := primary[m.SQL]; len(keys) > 1 {
			m.Key, m.KeySQL = m.Name+"Key", ""
			if packageNameUsed(file, m.Key) {
				return nil, fmt.Errorf("%s conflicts with generated composite key type", m.Key)
			}
			for _, key := range keys {
				i := slices.IndexFunc(m.Fields, func(f field) bool { return f.Kind == "scalar" && f.SQL == key })
				if i < 0 || strings.HasPrefix(m.Fields[i].Type, "*") {
					return nil, fmt.Errorf("%s requires a non-null scalar field for primary key column %s", m.Name, key)
				}
				m.KeyParts = append(m.KeyParts, m.Fields[i])
			}
		}
		if m.Key == "" {
			return nil, fmt.Errorf("%s.%s needs an ID field for table %s with underlying type int64 or string", file.Name.Name, name, m.SQL)
		}
		if len(m.KeyParts) == 0 {
			switch m.keyBase(m.Key) {
			case "int64", "string", "":
			case "int", "int8", "int16", "int32":
				if primary == nil {
					return nil, fmt.Errorf("%s.%s: assigned integer keys require schema sync", m.Name, m.KeyName())
				}
			default:
				return nil, fmt.Errorf("%s.%s.%s (%s) maps to %s.%s and requires underlying type int64 or string", file.Name.Name, name, m.KeyName(), m.Key, m.SQL, m.KeySQL)
			}
		}
		out = append(out, m)
	}
	if len(cols) != 0 {
		return nil, fmt.Errorf("unknown column overrides: %v", cols)
	}
	return out, addRelations(fset, file, out)
}

// source emits only mapping glue; query and write implementations live in orm.
const source = `// Code generated by ormgen. DO NOT EDIT.
package {{.Package}}
import ({{if .UsesTime}}"time";{{end}}{{range .Imports}}{{.}};{{end}}"context"; "goforj.dev/orm/gorm"; "gorm.io/gorm")

// Store provides the application's typed tables on one connection source.
type Store struct { scope *orm.Source
within orm.Transaction
{{range .Models}}{{.Name}}s {{.Name}}Table
{{end}} }
{{range .Models}}{{$m:=.}}{{if .GenerateRelations}}
// {{.Name}}Relations holds the related records requested by this query.
type {{.Name}}Relations struct {
{{range .Navigations}}{{.Name}} {{if eq .Kind "many"}}[]{{else}}*{{end}}{{.Type}}
{{end}}}
{{end}}
// {{.Name}}Table names the columns and navigations of {{.SQL}}.
type {{.Name}}Table struct { orm.Table[{{.Name}},{{.Key}}]
{{if .HasTableMethods}}store *Store
{{end}}{{range .Fields}}{{.Name}} {{if eq .Kind "one"}}*orm.One[{{$m.Name}},{{.Type}}]{{else if eq .Kind "many"}}*orm.Many[{{$m.Name}},{{.Type}},{{$m.Key}}]{{else}}orm.Column[{{$m.Name}},{{.Type}}]{{end}}
{{end}}}
{{end}}
// NewStore binds a regular GORM pool or an existing transaction.
func NewStore(db *gorm.DB)*Store{return OpenStore(orm.Bind(db))}
// OpenStore lets GoForj resolve its transaction from the operation's context.
func OpenStore(resolve orm.Source,within orm.Transaction)*Store{
s:=&Store{within:within,scope:&resolve}
{{range .Models}}{{$m:=.}}
s.{{.Name}}s.Table=orm.DefineInStore(&resolve,{{printf "%q" .SQL}},{{printf "%q" .KeySQL}},func(m *{{.Name}})*{{.Key}}{return &m.{{.KeyName}}})
{{range .Fields}}s.{{$m.Name}}s.{{.Name}}={{if eq .Name $m.KeyName}}s.{{$m.Name}}s.Primary(){{else if eq .Kind "one"}}orm.Reference(s.{{$m.Name}}s.Table,func(m *{{$m.Name}},v *{{.Type}}){m.{{.Name}}=v}){{else if eq .Kind "many"}}orm.Collection(s.{{$m.Name}}s.Table,func(m *{{$m.Name}},v []{{.Type}}){ {{.CollectionAssignment "m"}}}){{else}}orm.{{or .Mapper "Field"}}(s.{{$m.Name}}s.Table,{{printf "%q" .SQL}},func(m *{{$m.Name}})*{{.Type}}{return &m.{{.Name}}}){{end}}
{{end}}{{end}}{{range .Models}}{{if .HasTableMethods}}s.{{.Name}}s.store = s
{{end}}{{range .Inferred}}{{.}}
{{end}}{{if .HasRelationships}}new({{.Name}}).Relationships(s)
{{end}}{{end}}{{range .Models}}{{$m:=.}}{{range .Fields}}{{if ne .Kind "scalar"}}s.{{$m.Name}}s.{{.Name}}.RequireMapping("{{$m.Name}}.{{.Name}}")
{{end}}{{end}}{{end}}return s}
// HasMany binds a collection and its inverse on this store.
func(s *Store) HasMany(collection orm.CollectionField,key orm.ColumnField,inverse orm.ReferenceField){orm.BindHasMany(s.scope,collection,key,inverse)}
// Transaction delegates to the owning database and preserves its callback context across repositories.
func(s *Store) Transaction(ctx context.Context, work func(context.Context)error)error{return s.within(ctx,work)}
`

// generate formats the full output before replacing the generated file.
func generate(names, cols optionList) error {
	if len(names) == 0 {
		return fmt.Errorf("at least one -model is required")
	}
	fset := token.NewFileSet()
	packages, err := parser.ParseDir(fset, ".", func(info os.FileInfo) bool {
		return info.Name() != "store_gen.go" && !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		return err
	}
	if len(packages) != 1 {
		return fmt.Errorf("expected one model package, found %d", len(packages))
	}
	var file *ast.File
	for _, pkg := range packages {
		file = ast.MergePackageFiles(pkg, 0)
	}
	models, err := inspect(fset, file, names, cols)
	if err != nil {
		return err
	}
	data, err := renderStore(file.Name.Name, models)
	if err != nil {
		return err
	}
	return os.WriteFile("store_gen.go", data, 0644)
}

// renderStore formats the bindings before any model source is updated.
func renderStore(pkg string, models []model) ([]byte, error) {
	for _, m := range models {
		for key, pos := range m.StoreKeyPositions {
			if _, ok := m.fieldNamed(key); !ok {
				return nil, fmt.Errorf("%s: unknown HasMany key %s.%s", pos, m.Name, key)
			}
		}
	}
	var b bytes.Buffer
	err := template.Must(template.New("store").Parse(source)).Execute(&b, bindingPackage{pkg, models})
	if err != nil {
		return nil, err
	}
	return format.Source(b.Bytes())
}

// main handles help before opening a connection or touching model files.
func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil && err != flag.ErrHelp {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run keeps the original flag-only generator available to existing go:generate directives.
func run(args []string, out, diagnostics io.Writer) error {
	if len(args) == 1 && (args[0] == "version" || args[0] == "-version" || args[0] == "--version") {
		version := "(devel)"
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
			version = info.Main.Version
		}
		_, err := fmt.Fprintln(out, "ormgen", version)
		return err
	}
	if len(args) == 2 && args[0] == "help" {
		args = []string{args[1], "-h"}
	}
	if len(args) > 0 && (args[0] == "sync" || args[0] == "make:model") {
		return schemaCommandWithOutput(args[0], args[1:], out, diagnostics)
	}
	set := flag.NewFlagSet("ormgen", flag.ContinueOnError)
	set.SetOutput(diagnostics)
	set.Usage = func() {
		fmt.Fprintln(set.Output(), `ormgen generates typed queries from Go models and a database schema.

Set ORM_DATABASE to a SQLite file or a PostgreSQL or MySQL DSN.

  ormgen version
  ormgen make:model -table monitors -dir internal/uptime
  ormgen sync -dir internal/uptime -diff
  ormgen sync -dir internal/uptime
  ormgen sync -dir internal/uptime -check

Use "ormgen make:model -h" or "ormgen sync -h" for command options.

Legacy store generation flags`)
		set.PrintDefaults()
	}
	dir := set.String("dir", ".", "model package directory")
	var names, cols optionList
	set.Var(&names, "model", "GoType=table")
	set.Var(&cols, "column", "GoType.Field=column")
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		set.Usage()
		if len(args) == 0 {
			return fmt.Errorf("expected a command or -model")
		}
		return nil
	}
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q, run ormgen -h for usage", set.Arg(0))
	}
	if err := os.Chdir(*dir); err != nil {
		return err
	}
	return generate(names, cols)
}

// packageNameUsed prevents generated key types from shadowing application declarations.
func packageNameUsed(file *ast.File, name string) bool {
	for _, d := range file.Decls {
		switch node := d.(type) {
		case *ast.FuncDecl:
			if node.Recv == nil && node.Name.Name == name {
				return true
			}
		case *ast.GenDecl:
			for _, sp := range node.Specs {
				switch spec := sp.(type) {
				case *ast.TypeSpec:
					if spec.Name.Name == name {
						return true
					}
				case *ast.ValueSpec:
					for _, n := range spec.Names {
						if n.Name == name {
							return true
						}
					}
				}
			}
		}
	}
	return false
}
