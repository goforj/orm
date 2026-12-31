package main

import (
	"fmt"
	"go/token"
	"slices"
	"strings"
)

// reservedSQLNames protects the fields and promoted methods of every keyed model query.
// The query surface contract checks this list against a compiled generated query.
const reservedSQLNames = `
Bound Query
Add All AllAfter AllWithCount AtVersion Batches ByID CompareAndSwap Count Debug Defaults
Delete DeleteRecord DeleteWhere Each Edit Exists Filter FindOrCreate First ForUpdate
GroupBy InnerJoinAs Insert InsertMany InsertManyWithoutIDs InsertOrIgnore InsertRelated
InsertReturning InsertWithDefaults Inspect Join LeftJoinAs Limit Load
MySQLBatchConflicts NoWait Offset OnConflict OnlyDeleted OrderBy OrderByDesc PageAfter
Report Restore Save Select SkipLocked Sort Update UpdateByID UpdateColumn UpdateEach
UpdateOne Upsert UpsertMany Where WhereAny WhereHas WhereHasAtLeast WhereID WhereIDs
WhereIn WhereMissing WhereNot WhereNotIn With
`

// reservedSelectors includes embedded fields as well as promoted methods.
var reservedSelectors = strings.Fields(reservedSQLNames)

// validate rejects mismatched SQL commands and names before generating any declarations.
func (s sqlStatement) validate(m model, verb string, mutation bool) error {
	one := s.Cmd == ":one"
	execOnly := s.Cmd == ":exec" || s.Cmd == ":execrows"
	if verb == "" {
		return fmt.Errorf("empty SQL statement")
	}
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
	if (m.SQL != "" && slices.Contains(reservedSelectors, s.Name)) || s.Name == "SQLGroup" || s.Name == m.Name+"Query" {
		return fmt.Errorf("method already exists on %sQuery", m.Name)
	}
	for _, link := range m.QueryLinks {
		if s.Name == "With"+link.Field() || s.Name == "Edit"+link.Field() {
			return fmt.Errorf("method conflicts with relationship %s", link.Field())
		}
	}
	return nil
}

// sqlMethod holds the checked signature shared by the query and its terminals.
type sqlMethod struct {
	sqlStatement
	owner, file, dialect string
	group, write         bool
	result               sqlResult
	args                 sqlArguments
}

// render leaves WITH statements eager because a CTE can contain a write.
func (s sqlStatement) render(out *sqlMethods, m model, file, dialect string, models []model) error {
	lexer := sqlLexer{dialect, s.Text}
	first, ok := lexer.next()
	if !ok {
		return fmt.Errorf("cannot determine the SQL command. Start with a statement outside executable comments")
	}
	verb := strings.ToUpper(first)
	mutation := verb == "UPDATE" || verb == "DELETE" || verb == "INSERT"
	if err := s.validate(m, verb, mutation); err != nil {
		return err
	}
	read := m.SQL != "" && verb == "SELECT"
	result, err := s.result(out, m, dialect, models, read)
	if err != nil {
		return err
	}
	args, err := s.arguments(out, m, dialect, models, read, mutation)
	if err != nil {
		return err
	}
	if result.suggestedOrder != "" && out.warnings != nil {
		fmt.Fprintf(out.warnings, "%s: %s returns the %s projection. To return %s, use this column order: %s\n", file, s.Name, result.name, m.Name, result.suggestedOrder)
	}
	method := sqlMethod{
		sqlStatement: s, owner: m.Name, file: file, dialect: dialect,
		group: m.SQL == "", write: verb != "SELECT", result: result, args: args,
	}
	if read || s.adjustedResult {
		out.requiresModelSQL = true
	}
	if read {
		method.readMethod(out)
	} else {
		method.directMethod(out)
	}
	return nil
}

// directMethod keeps standalone reports and writes on their context-first API.
func (s sqlMethod) directMethod(out *sqlMethods) {
	params := append([]string{"ctx " + out.usePackage("context") + ".Context"}, s.args.params...)
	fmt.Fprintf(out, "\n// %s runs the statement in %s on the current session.\nfunc (q %sQuery) %s(%s", s.Name, s.file, s.owner, s.Name, strings.Join(params, ", "))
	switch s.Cmd {
	case ":exec":
		fmt.Fprintln(out, ") error {")
	case ":execrows":
		fmt.Fprintln(out, ") (int64,error) {")
	case ":one":
		fmt.Fprintf(out, ") (%s, error) {\n", s.result.name)
	default:
		fmt.Fprintf(out, ") ([]%s, error) {\n", s.result.name)
	}
	s.execution(out, "q.Query", fmt.Sprint(s.Cmd == ":one"))
}

// readMethod keeps the inputs on a value so building a read needs neither a
// closure nor an open connection. A :one statement cannot be used with All.
func (s sqlMethod) readMethod(out *sqlMethods) {
	query := s.owner + s.Name + "Query"
	ctx := out.usePackage("context") + ".Context"
	fmt.Fprintf(out, "\n// %s binds the inputs to %s without executing SQL.\ntype %s struct {\nsource orm.Query[%s]\n", query, s.Name, query, s.owner)
	for _, param := range s.args.params {
		fmt.Fprintln(out, param)
	}
	fmt.Fprintln(out, "}")
	terminal := "First"
	if s.Cmd == ":many" {
		terminal = "All or First"
	}
	fmt.Fprintf(out, "\n// %s builds the query in %s. Call %s to run it.\n", s.Name, s.file, terminal)
	fmt.Fprintln(out, "// Start from a fresh model query. Put filters, ordering and limits in the SQL file.")
	fmt.Fprintf(out, "func (q %sQuery) %s(%s) %s {\n", s.owner, s.Name, strings.Join(s.args.params, ", "), query)
	out.WriteString(s.args.capture)
	fmt.Fprintf(out, "return %s{source:q.Query", query)
	for _, name := range s.args.inputs {
		fmt.Fprintf(out, ",%s:%s", name, name)
	}
	fmt.Fprintln(out, "}\n}")
	fmt.Fprintln(out, "\n// First scans one row or returns sql.ErrNoRows if none match.")
	fmt.Fprintln(out, "// Add LIMIT 1 to the SQL if the database should return at most one row.")
	fmt.Fprintf(out, "func (q %s) First(ctx %s) (%s,error) {\n", query, ctx, s.result.name)
	if s.Cmd == ":one" {
		s.execution(out, "q.source", "true")
		return
	}
	fmt.Fprintln(out, "return orm.SQLStatement{}.First(q.rows(ctx,true))\n}")
	fmt.Fprintf(out, "\n// All reads every row in the order specified by the SQL.\nfunc (q %s) All(ctx %s) ([]%s,error) { return q.rows(ctx,false) }\n", query, ctx, s.result.name)
	fmt.Fprintf(out, "\n// rows shares the mapped scan between First and All.\nfunc (q %s) rows(ctx %s, one bool) ([]%s,error) {\n", query, ctx, s.result.name)
	s.execution(out, "q.source", "one")
}

// execution shares binding and return semantics across direct calls and deferred terminals.
func (s sqlMethod) execution(out *sqlMethods, source, oneExpr string) {
	args := s.args.args
	one := s.Cmd == ":one"
	fmt.Fprintf(out, "statement:=orm.SQLStatement{Dialect:%q,Text:%q,Write:%t,One:%s", s.dialect, strings.TrimSpace(s.Text), s.write, oneExpr)
	switch {
	case s.group:
		fmt.Fprintln(out, ",DB:q.db}")
		for _, v := range s.variants {
			fmt.Fprintf(out, "statement.UseDialect(%q,%q)\n", v.dialect, v.text)
		}
	case s.result.full:
		fmt.Fprintln(out, "}")
	default:
		fmt.Fprintf(out, "}.Bind(%s)\n", source)
	}
	if s.Cmd == ":exec" || s.Cmd == ":execrows" {
		if s.Cmd == ":exec" {
			fmt.Fprintf(out, "_,err:=statement.Exec(ctx%s)\nreturn err\n}\n", args)
		} else {
			fmt.Fprintf(out, "return statement.Exec(ctx%s)\n}\n", args)
		}
		return
	}
	fmt.Fprint(out, "return ")
	if one {
		fmt.Fprint(out, "statement.First(")
	}
	if s.result.full {
		fmt.Fprintf(out, "statement.Models(ctx,%s%s)", source, args)
	} else {
		fmt.Fprintf(out, "statement.Projection(ctx,%d,func(row *%s,d *orm.SQLRow){\n%s}%s)", s.result.size, s.result.name, s.result.bind, args)
	}
	if one {
		fmt.Fprint(out, ")")
	}
	fmt.Fprintln(out, "\n}")
}
