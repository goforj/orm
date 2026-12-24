package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// sqlColumn captures the subset of sqlc metadata understood by this SQLite prototype.
type sqlColumn struct {
	Name        string
	Original    string `json:"original_name"`
	NotNull     bool   `json:"not_null"`
	Type, Table struct{ Name string }
}

// sqlStatement keeps sqlc responsible for parsing SQL and expanding stars.
type sqlStatement struct {
	Name, Text, Cmd string
	Columns         []sqlColumn
	Params          []struct{ Column sqlColumn }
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

// addNamedSQL leaves standalone sqlc files alone unless their author opts in.
func addNamedSQL(db *catalog, dir, pkg string, models []model, source []byte) ([]byte, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var methods bytes.Buffer
	owners := make(map[string]model)
	for _, m := range models {
		owners[m.Name] = m
	}
	seen := make(map[string]string)
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		owner := goName(strings.TrimSuffix(name, ".sql"))
		m, modelBacked := owners[owner]
		data, group, err := queryFile(filepath.Join(dir, name), modelBacked)
		if err != nil {
			return nil, err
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
		if db.dialect != "sqlite" {
			return nil, fmt.Errorf("%s: named SQL prototype requires SQLite", name)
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
type %[1]sQuery struct { orm.SQLGroup[%[1]s] }

// Query binds the report to a pool or transaction.
func (%[1]s) Query(db orm.DB) %[1]sQuery {
	return %[1]sQuery{orm.BindSQL[%[1]s](db)}
}
`, owner, name)
		}
		stmts, err := analyzeSQL(db, name, data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, stmt := range stmts {
			if err := stmt.render(&methods, m, name); err != nil {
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
	source = bytes.Replace(source, header, append(header, []byte("import \"context\"\n")...), 1)
	return format.Source(append(source, methods.Bytes()...))
}

// analyzeSQL passes schema definitions to sqlc without copying data or exposing the connection.
func analyzeSQL(db *catalog, name string, data []byte) ([]sqlStatement, error) {
	dir, err := os.MkdirTemp("", "ormgen-sql-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	rows, err := db.query("SELECT sql FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var schema strings.Builder
	for rows.Next() {
		var ddl string
		if err := rows.Scan(&ddl); err != nil {
			return nil, err
		}
		fmt.Fprintln(&schema, ddl+";")
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	config := fmt.Sprintf(`{"version":"2","sql":[{"engine":"sqlite","schema":"_schema.sql","queries":%q,"gen":{"json":{"out":"out"}}}]}`, name)
	for file, body := range map[string][]byte{"sqlc.json": []byte(config), "_schema.sql": []byte(schema.String()), name: data} {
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
	var request struct{ Queries []sqlStatement }
	if err := json.Unmarshal(out, &request); err != nil {
		return nil, err
	}
	if len(request.Queries) == 0 {
		return nil, fmt.Errorf("no queries found")
	}
	return request.Queries, nil
}

// scalar refuses unknown types instead of silently scanning into an incorrect type.
func (c sqlColumn) scalar() (string, error) {
	t := map[string]string{"integer": "int64", "text": "string", "real": "float64", "boolean": "bool"}[strings.ToLower(c.Type.Name)]
	if t == "" {
		return "", fmt.Errorf("unsupported column %q of type %q", c.Name, c.Type.Name)
	}
	if !c.NotNull {
		t = "*" + t
	}
	return t, nil
}

// completeModel requires an exact match in binding order, including table provenance.
func (s sqlStatement) completeModel(m model) bool {
	if len(s.Columns) != len(m.Fields) {
		return false
	}
	for i, c := range s.Columns {
		if c.Table.Name != m.SQL || c.Original != m.Fields[i].SQL || c.Name != c.Original {
			return false
		}
	}
	return true
}

// render puts each terminal operation on the generated query for its owning file.
func (s sqlStatement) render(out *bytes.Buffer, m model, file string) error {
	one := s.Cmd == ":one"
	if len(strings.Fields(s.Text)) == 0 || (!one && s.Cmd != ":many") || !strings.EqualFold(strings.Fields(s.Text)[0], "SELECT") {
		return fmt.Errorf("expected SELECT with :one or :many")
	}
	if !token.IsExported(s.Name) || !token.IsIdentifier(s.Name) {
		return fmt.Errorf("expected an exported method name")
	}
	// Do not shadow an existing method promoted from the ORM builder.
	const reserved = " Bound Query Add All AllAfter AllWithCount AtVersion Batches ByID CompareAndSwap Count Debug Defaults Delete DeleteRecord DeleteWhere Each Edit Exists Filter FindOrCreate First ForUpdate GroupBy InnerJoinAs Insert InsertMany InsertManyWithoutIDs InsertOrIgnore InsertRelated InsertReturning InsertWithDefaults Inspect Join LeftJoinAs Limit Load MySQLBatchConflicts NoWait Offset OnConflict OnlyDeleted OrderBy OrderByDesc PageAfter Report Restore Save Select SkipLocked Sort Update UpdateByID UpdateColumn UpdateEach UpdateOne Upsert UpsertMany Where WhereAny WhereHas WhereHasAtLeast WhereID WhereIDs WhereIn WhereMissing WhereNot WhereNotIn With "
	if (m.SQL != "" && strings.Contains(reserved, " "+s.Name+" ")) || s.Name == "SQLGroup" {
		return fmt.Errorf("method already exists on %sQuery", m.Name)
	}
	for _, link := range m.QueryLinks {
		if s.Name == "With"+link.Field() || s.Name == "Edit"+link.Field() {
			return fmt.Errorf("method conflicts with relationship %s", link.Field())
		}
	}
	result := m.Name
	full := m.SQL != "" && s.completeModel(m)
	source := "q.Query"
	if m.SQL == "" {
		source = "q.SQLGroup"
	}
	var bind strings.Builder
	if !full {
		result += s.Name
		fmt.Fprintf(out, "\n// %s contains the columns returned by %s.\ntype %s struct {\n", result, s.Name, result)
		seen := map[string]bool{}
		for i, c := range s.Columns {
			field := goName(c.Name)
			if !token.IsIdentifier(field) || !token.IsExported(field) || seen[field] {
				return fmt.Errorf("give column %d a distinct SQL alias", i+1)
			}
			seen[field] = true
			if c.Table.Name == m.SQL && m.storage[c.Original] != "" {
				return fmt.Errorf("stored field %s requires a full model", field)
			}
			t, err := c.scalar()
			if err != nil {
				return err
			}
			fmt.Fprintln(out, field, t)
			fmt.Fprintf(&bind, "d[%d] = &row.%s\n", i, field)
		}
		fmt.Fprintln(out, "}")
	}
	ret := result
	if !one {
		ret = "[]" + result
	}
	var params, args strings.Builder
	var fields, types []string
	named := len(s.Params) > 2
	for _, p := range s.Params {
		t, err := p.Column.scalar()
		if err != nil {
			return err
		}
		field := goName(p.Column.Name)
		if !token.IsIdentifier(field) || !token.IsExported(field) || slices.Contains(fields, field) {
			return fmt.Errorf("use distinct sqlc.arg names for ambiguous parameters")
		}
		named = named || slices.Contains(types, t)
		fields = append(fields, field)
		types = append(types, t)
	}
	if named {
		input := m.Name + s.Name + "Params"
		fmt.Fprintf(out, "\n// %s names the inputs to %s.\ntype %s struct {\n", input, s.Name, input)
		fmt.Fprintf(&params, ", params %s", input)
		for i, f := range fields {
			fmt.Fprintln(out, f, types[i])
			fmt.Fprintf(&args, ", params.%s", f)
		}
		fmt.Fprintln(out, "}")
	} else {
		for i, f := range fields {
			name := strings.ToLower(f[:1]) + f[1:]
			if f == "ID" {
				name = "id"
			}
			if !token.IsIdentifier(name) || slices.Contains([]string{"ctx", "q", "orm", "statement", "int64", "string", "bool", "float64", "any", "error"}, name) {
				name = fmt.Sprintf("arg%d", i+1)
			}
			fmt.Fprintf(&params, ", %s %s", name, types[i])
			fmt.Fprintf(&args, ", %s", name)
		}
	}
	fmt.Fprintf(out, "\n// %s runs the statement in %s on the current session.\nfunc (q %sQuery) %s(ctx context.Context%s", s.Name, file, m.Name, s.Name, params.String())
	fmt.Fprintf(out, ") (%s, error) {\nconst statement = %q\nreturn ", ret, s.Text)
	if one {
		fmt.Fprint(out, "orm.SQLFirst(")
	}
	if full {
		fmt.Fprintf(out, "orm.SQLModels(ctx,q.Query,statement,%t%s)", one, args.String())
	} else {
		fmt.Fprintf(out, "orm.SQLProjection(ctx,%s,statement,%t,%d,func(row *%s,d []any){\n%s}%s)", source, one, len(s.Columns), result, bind.String(), args.String())
	}
	if one {
		fmt.Fprint(out, ")")
	}
	fmt.Fprintln(out, "\n}")
	return nil
}
