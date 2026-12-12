package main

import (
	"database/sql"
	"fmt"
	"strings"
)

// catalog keeps driver-specific metadata separate from the generated application runtime.
type catalog struct {
	query   func(string, ...any) (*sql.Rows, error)
	dialect string
}

type catalogColumn struct {
	name, typ                      string
	nullable, computed, hasDefault bool
}

// baseType drops size constraints before matching scalar types.
func (c catalogColumn) baseType() string {
	name, _, _ := strings.Cut(c.typ, "(")
	return strings.ToUpper(strings.TrimSpace(name))
}

// columns reads type and write semantics together so scaffolding and sync agree on generated columns.
func (db *catalog) columns(table string) ([]catalogColumn, error) {
	var query string
	switch db.dialect {
	case "sqlite":
		query = `SELECT name,type,"notnull"=0 AND pk=0,hidden IN (2,3),dflt_value IS NOT NULL
			FROM pragma_table_xinfo(?) WHERE hidden<>1 ORDER BY cid`
	case "mysql":
		query = `SELECT column_name,data_type,is_nullable='YES',generation_expression<>'',
			(column_default IS NOT NULL OR extra LIKE '%auto_increment%')
			FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ordinal_position`
	case "postgres":
		query = `SELECT a.attname,CASE WHEN t.typname='bpchar' THEN 'char' ELSE t.typname END,
			NOT a.attnotnull,(a.attgenerated<>'' OR a.attidentity='a'),
			(a.atthasdef OR a.attidentity='d')
			FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid
			WHERE a.attrelid=to_regclass($1) AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`
	default:
		return nil, fmt.Errorf("unsupported database %s", db.dialect)
	}
	rows, err := db.query(query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []catalogColumn
	for rows.Next() {
		var c catalogColumn
		if err := rows.Scan(&c.name, &c.typ, &c.nullable, &c.computed, &c.hasDefault); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// names preserves the key order specified by the catalog query.
func (db *catalog) names(query, table string) ([]string, error) {
	rows, err := db.query(query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
