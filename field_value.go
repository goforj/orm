package orm

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
)

// fieldCodec converts a stored value in both directions.
type fieldCodec interface {
	sql.Scanner
	driver.Valuer
}

// scansAssignedKey distinguishes models that decode assigned keys from
// write-only bindings, which have no scan destinations.
func (m *Model[T]) scansAssignedKey() bool {
	if m.Bind == nil {
		return false
	}
	dest := make([]any, len(m.Columns))
	m.Bind(new(T), dest)
	for _, name := range m.keys() {
		if idx := slices.Index(m.Columns, name); idx >= 0 {
			if _, ok := dest[idx].(fieldCodec); ok {
				return true
			}
		}
	}
	return false
}

// decodeAssignedKey makes the published key match a subsequent read. Inserts
// accept the stored value for value fields with pointer-only encoders.
func (m *Model[T]) decodeAssignedKey(row *T) error {
	dest := make([]any, len(m.Columns))
	m.Bind(row, dest)
	for _, name := range m.keys() {
		i := slices.Index(m.Columns, name)
		if i < 0 {
			return errors.New("unmapped key")
		}
		codec, ok := dest[i].(fieldCodec)
		if !ok {
			continue
		}
		value := reflect.ValueOf(codec).Elem().Interface()
		if _, ok := value.(driver.Valuer); ok {
			continue
		}
		stored, err := driver.DefaultParameterConverter.ConvertValue(value)
		if err != nil {
			return err
		}
		if err := codec.Scan(stored); err != nil {
			return err
		}
		encoded, err := codec.Value()
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(encoded, stored) {
			return errors.New("assigned key does not round trip")
		}
	}
	return nil
}

// scannedArgument restores the storage form of a decoded value field. A
// pointer-only Valuer without a matching Scanner must leave value fields alone.
func scannedArgument(value any) any {
	if value == nil || nilWriteValue(value) {
		return nil
	}
	if _, ok := value.(driver.Valuer); ok {
		return value
	}
	typ := reflect.TypeOf(value)
	if typ.Kind() == reflect.Pointer || typ.PkgPath() == "" {
		return value
	}
	ptr := reflect.PointerTo(typ)
	if !ptr.Implements(reflect.TypeFor[fieldCodec]()) {
		return value
	}
	copyValue := reflect.New(typ)
	copyValue.Elem().Set(reflect.ValueOf(value))
	return copyValue.Interface()
}

// boundFieldValue strips the address added by Bind before restoring the stored value.
func boundFieldValue(dest any) (driver.Value, error) {
	slot := reflect.ValueOf(dest)
	if slot.Kind() != reflect.Pointer || slot.IsNil() {
		return nil, errors.New("invalid field binding")
	}
	return driver.DefaultParameterConverter.ConvertValue(scannedArgument(slot.Elem().Interface()))
}
