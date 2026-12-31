package orm

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
)

// SQLRow collects projection destinations in the physical order supplied by sqlc.
type SQLRow struct {
	config *Config
	dest   []any
	finish []func() error
	err    error
}

// Field binds an ordinary projection column.
func (r *SQLRow) Field(dest any) { r.dest = append(r.dest, dest) }

// Stored decodes a projected column through its model's storage declaration.
func (r *SQLRow) Stored[T any](m *Model[T], name string, dest any) {
	if r.err != nil {
		return
	}
	f, err := m.Storage[name].resolve(r.config)
	if err != nil {
		r.err = err
		return
	}
	r.Field(&storageTarget{storage: f, target: dest})
}

// Model binds a complete non-nullable model inside a projection.
func (r *SQLRow) Model[T any](m *Model[T], row *T) {
	if r.err != nil {
		return
	}
	if err := validateMapping(&Query[T]{model: m}, r.config); err != nil {
		r.err = err
		return
	}
	offset := len(r.dest)
	r.dest = append(r.dest, make([]any, len(m.Columns))...)
	dest := r.dest[offset:]
	m.Bind(row, dest)
	m.bindStorage(r.config, m.Columns, dest)
}

// Optional stages an outer join until database/sql has distinguished
// the absent record from a present record whose fields hold zero values.
func (r *SQLRow) Optional[T any](m *Model[T], target **T) {
	if r.err != nil {
		return
	}
	row := new(T)
	offset := len(r.dest)
	r.Model(m, row)
	if r.err != nil {
		return
	}
	slots := r.dest[offset:]
	dest := append([]any(nil), slots...)
	for i, slot := range dest {
		if stored, ok := slot.(*storageTarget); ok {
			slots[i] = &stored.binaryValue
		} else {
			slots[i] = reflect.New(reflect.TypeOf(slot)).Interface()
		}
	}
	r.finish = append(r.finish, func() error {
		missing := true
		for i, slot := range slots {
			if stored, ok := dest[i].(*storageTarget); ok {
				missing = missing && stored.binaryValue == nil
			} else if !optionalValue(slot).IsNil() {
				missing = false
			}
		}
		if missing {
			*target = nil
			return nil
		}
		for i, slot := range slots {
			if stored, ok := dest[i].(*storageTarget); ok {
				if err := stored.decode(); err != nil {
					return err
				}
				continue
			}
			value := optionalValue(slot)
			field := reflect.ValueOf(dest[i]).Elem()
			if value.IsNil() {
				// The staging pointer suppresses Scan(nil) until we know a row exists.
				if scanner, ok := dest[i].(sql.Scanner); ok {
					if err := scanner.Scan(nil); err != nil {
						return fmt.Errorf("orm: scan joined column %s: %w", m.Columns[i], err)
					}
					continue
				}
				if field.Kind() != reflect.Pointer && field.Kind() != reflect.Slice {
					return errors.New("orm: unexpected NULL in joined model")
				}
				continue
			}
			field.Set(value.Elem())
		}
		*target = row
		return nil
	})
}

// optionalValue finds the staged pointer even when binary binding has
// replaced the scan destination with a wrapper that preserves empty BLOBs.
func optionalValue(slot any) reflect.Value {
	if binary, ok := slot.(binaryTarget); ok {
		return binary.field
	}
	return reflect.ValueOf(slot).Elem()
}
