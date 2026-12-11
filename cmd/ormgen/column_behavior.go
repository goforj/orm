package main

import (
	"fmt"

	"gorm.io/gorm"
)

// mapColumnBehavior derives write permissions from the live schema each time sync runs.
func mapColumnBehavior(db *gorm.DB, m *model) error {
	var query string
	switch db.Dialector.Name() {
	case "sqlite":
		query = "SELECT name, hidden IN (2,3) AS is_computed, dflt_value IS NOT NULL AS has_default FROM pragma_table_xinfo(?)"
	case "mysql":
		query = "SELECT column_name AS name, generation_expression <> '' AS is_computed, (column_default IS NOT NULL OR extra LIKE '%auto_increment%') AS has_default FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=?"
	case "postgres":
		query = "SELECT attname AS name, (attgenerated <> '' OR attidentity = 'a') AS is_computed, (atthasdef OR attidentity = 'd') AS has_default FROM pg_attribute WHERE attrelid=to_regclass(?) AND attnum>0 AND NOT attisdropped"
	default:
		return fmt.Errorf("unsupported database %s", db.Dialector.Name())
	}
	var rows []struct {
		Name                   string
		IsComputed, HasDefault bool
	}
	if err := db.Raw(query, m.SQL).Scan(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var mapper string
		switch {
		case row.IsComputed:
			mapper = "GeneratedField"
		case row.HasDefault:
			mapper = "DefaultField"
		default:
			continue
		}
		for i, f := range m.Fields {
			if f.Kind == "scalar" && f.SQL == row.Name && f.Name != "ID" {
				m.Fields[i].Mapper = mapper
				break
			}
		}
	}
	return nil
}
