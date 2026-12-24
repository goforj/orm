package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"go/token"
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

// addNamedSQL only invokes sqlc for a model with a matching SQL source file.
func addNamedSQL(db *catalog, dir, pkg string, models []model, source []byte) ([]byte, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var methods bytes.Buffer
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		for _, m := range models {
			if goName(strings.TrimSuffix(name, ".sql")) != m.Name {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			if !bytes.Contains(data, []byte("-- name:")) {
				continue
			}
			if db.dialect != "sqlite" {
				return nil, fmt.Errorf("%s: named SQL prototype requires SQLite", name)
			}
			stmts, err := analyzeSQL(db, name, data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			for _, s := range stmts {
				if err := s.render(&methods, m, name); err != nil {
					return nil, fmt.Errorf("%s: %s: %w", name, s.Name, err)
				}
			}
		}
	}
	if methods.Len() == 0 {
		return source, nil
	}
	header := []byte("package " + pkg + "\n")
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
	if strings.Contains(reserved, " "+s.Name+" ") {
		return fmt.Errorf("method already exists on %sQuery", m.Name)
	}
	for _, link := range m.QueryLinks {
		if s.Name == "With"+link.Field() || s.Name == "Edit"+link.Field() {
			return fmt.Errorf("method conflicts with relationship %s", link.Field())
		}
	}
	result := m.Name
	full := s.completeModel(m)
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
		fmt.Fprintf(out, "orm.SQLProjection(ctx,q.Query,statement,%t,%d,func(row *%s,d []any){\n%s}%s)", one, len(s.Columns), result, bind.String(), args.String())
	}
	if one {
		fmt.Fprint(out, ")")
	}
	fmt.Fprintln(out, "\n}")
	return nil
}
