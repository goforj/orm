package main

import (
	"fmt"
	"strings"
)

// sqlIdentifier preserves reserved words and literal delimiters in schema and column suggestions.
func sqlIdentifier(dialect, name string) string {
	quote := `"`
	if dialect == "mysql" {
		quote = "`"
	}
	return quote + strings.ReplaceAll(name, quote, quote+quote) + quote
}

// sqlSchema gives sqlc the schema of the active connection without sending it a DSN.
func (db *catalog) sqlSchema() (string, error) {
	if db.dialect == "sqlite" {
		rows, err := db.query("SELECT sql FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
		if err != nil {
			return "", err
		}
		defer rows.Close()
		var schema strings.Builder
		for rows.Next() {
			var ddl string
			if err := rows.Scan(&ddl); err != nil {
				return "", err
			}
			fmt.Fprintln(&schema, ddl+";")
		}
		return schema.String(), rows.Err()
	}
	// One catalog round trip preserves physical column order for SELECT * and embed.
	query := "SELECT table_name, column_name, column_type, is_nullable = 'NO' FROM information_schema.columns WHERE table_schema=DATABASE() ORDER BY table_name,ordinal_position"
	if db.dialect == "postgres" {
		query = `SELECT c.relname,a.attname,format_type(a.atttypid,a.atttypmod),a.attnotnull
   FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid=a.attrelid
   JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
   WHERE n.nspname=current_schema() AND c.relkind IN ('r','p','v','m','f')
   AND a.attnum>0 AND NOT a.attisdropped ORDER BY c.relname,a.attnum`
	}
	rows, err := db.query(query)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var schema strings.Builder
	var last string
	for rows.Next() {
		var table, column, typ string
		var required bool
		if err := rows.Scan(&table, &column, &typ, &required); err != nil {
			return "", err
		}
		if last != table {
			if last != "" {
				schema.WriteString(");\n")
			}
			fmt.Fprintf(&schema, "CREATE TABLE %s (", sqlIdentifier(db.dialect, table))
			last = table
		} else {
			schema.WriteString(", ")
		}
		fmt.Fprintf(&schema, "%s %s", sqlIdentifier(db.dialect, column), typ)
		if required {
			schema.WriteString(" NOT NULL")
		}
	}
	if last != "" {
		schema.WriteString(");\n")
	}
	return schema.String(), rows.Err()
}
