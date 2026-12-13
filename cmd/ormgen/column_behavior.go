package main

import (
	"fmt"
	"strings"
)

// mapColumnBehavior derives write permissions from the live schema each time sync runs.
func mapColumnBehavior(db *catalog, m *model) error {
	rows, err := db.columns(m.SQL)
	if err != nil {
		return err
	}
	// PostgreSQL preserves the case of quoted names. SQLite and MySQL fold column names.
	key := func(name string) string {
		if db.dialect == "postgres" {
			return name
		}
		return strings.ToLower(name)
	}
	columns := make(map[string]catalogColumn, len(rows))
	for _, col := range rows {
		columns[key(col.name)] = col
	}
	used := make(map[string]string, len(m.Fields))
	for i := range m.Fields {
		f := &m.Fields[i]
		if f.Kind != "scalar" {
			continue
		}
		name := key(f.SQL)
		col, found := columns[name]
		if prev, ok := used[name]; ok {
			return fmt.Errorf("%s.%s and %s.%s both map to %s.%s", m.Name, prev, m.Name, f.Name, m.SQL, f.SQL)
		}
		used[name] = f.Name
		if f.Mapper == "SoftDeleteField" {
			typ, err := scalarType(col)
			if !found || err != nil || typ != "*time.Time" || col.baseType() == "DATE" {
				return fmt.Errorf("%s.%s: soft deletion requires a nullable timestamp column at %s.%s", m.Name, f.Name, m.SQL, f.SQL)
			}
			if col.computed {
				return fmt.Errorf("%s.%s: soft deletion requires a writable timestamp", m.Name, f.Name)
			}
			continue
		}
		if !found {
			return fmt.Errorf("%s.%s maps to missing column %s.%s. Check the migration or set //orm:column on the field", m.Name, f.Name, m.SQL, f.SQL)
		}
		if f.SQL == m.KeySQL {
			// A literal default does not turn a caller-assigned integer into an identity.
			m.AssignedID = col.assigned && !col.computed
			continue
		}
		switch {
		case col.computed:
			f.Mapper = "GeneratedField"
		case col.hasDefault:
			f.Mapper = "DefaultField"
		}
	}
	return nil
}
