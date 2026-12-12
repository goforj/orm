package main

import "fmt"

// mapColumnBehavior derives write permissions from the live schema each time sync runs.
func mapColumnBehavior(db *catalog, m *model) error {
	rows, err := db.columns(m.SQL)
	if err != nil {
		return err
	}
	for _, f := range m.Fields {
		if f.Mapper != "SoftDeleteField" {
			continue
		}
		valid := false
		for _, c := range rows {
			if c.name == f.SQL {
				typ, err := scalarType(c)
				valid = err == nil && typ == "*time.Time"
				break
			}
		}
		if !valid {
			return fmt.Errorf("%s.%s: soft deletion requires a nullable timestamp column", m.Name, f.Name)
		}
	}
	for _, row := range rows {
		var mapper string
		switch {
		case row.computed:
			mapper = "GeneratedField"
		case row.hasDefault:
			mapper = "DefaultField"
		default:
			continue
		}
		for i, f := range m.Fields {
			if f.Kind == "scalar" && f.SQL == row.name && f.SQL != m.KeySQL {
				if f.Mapper == "SoftDeleteField" {
					if row.computed {
						return fmt.Errorf("%s.%s: soft deletion requires a writable timestamp", m.Name, f.Name)
					}
					break
				}
				m.Fields[i].Mapper = mapper
				break
			}
		}
	}
	return nil
}
