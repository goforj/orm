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

// insertDecoder locates writable value fields that database/sql reads through
// a pointer but inserts in their stored form. Write-only models have no Bind.
func (m *Model[T]) insertDecoder(required []Constraint) (fields func(*T) error, ids func([]T) error) {
	if m.Bind == nil {
		return nil, nil
	}
	probe, buf := rowBuffer[T](len(m.Columns))
	if buf == nil {
		buf = make([]any, len(m.Columns))
	}
	dest := buf
	m.Bind(&probe[0], dest)
	var indices []int
	for i, field := range dest {
		// Named scalar types can have codecs, so only bypass exact built-in destinations.
		switch field.(type) {
		case *string, *bool, *int, *int8, *int16, *int32, *int64, *uint, *uint8, *uint16, *uint32, *uint64, *float32, *float64, *[]byte:
			continue
		}
		if _, ok := field.(fieldCodec); !ok || requiredColumn(required, m.Columns[i]) || m.Storage[m.Columns[i]].serialized() {
			continue
		}
		if m.ID != nil && m.Columns[i] == m.generatedColumn() {
			ids = func(rows []T) error {
				for j := range rows {
					row := &rows[j]
					m.Bind(row, dest)
					if err := decodeGeneratedID(m.ID(row), dest[i].(fieldCodec)); err != nil {
						return err
					}
				}
				return nil
			}
			continue
		}
		typ := reflect.TypeOf(field)
		if typ.Kind() == reflect.Pointer && !typ.Elem().Implements(reflect.TypeFor[driver.Valuer]()) && slices.Contains(m.insertColumns(), m.Columns[i]) {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return nil, ids
	}
	// Each insert owns a scratch binding shared by its rows.
	return func(row *T) error {
		m.Bind(row, dest)
		for _, i := range indices {
			if err := decodeInserted(dest[i].(fieldCodec)); err != nil {
				return err
			}
		}
		return nil
	}, ids
}

// decodeGeneratedID converts the database integer into the same logical key
// as a normal read. Save treats a zero generated ID as a request to insert.
func decodeGeneratedID(id *int64, codec fieldCodec) error {
	stored := *id
	*id = 0
	if err := codec.Scan(stored); err != nil {
		return err
	}
	return verifyGeneratedID(*id, codec, stored)
}

// verifyGeneratedID requires the decoded ID to select the same row on a later Save.
func verifyGeneratedID(id int64, codec fieldCodec, stored int64) error {
	encoded, err := codec.Value()
	if err != nil {
		return err
	}
	if id == 0 || encoded != stored {
		return errors.New("generated key does not round trip")
	}
	return nil
}

// decodeInserted checks that the decoded field will identify the same stored
// value on reuse. Start with a fresh destination as a read would, since Scan
// may reuse a byte slice that the pending row shares with the caller.
func decodeInserted(codec fieldCodec) error {
	field := reflect.ValueOf(codec).Elem()
	stored, err := driver.DefaultParameterConverter.ConvertValue(field.Interface())
	if err != nil {
		return err
	}
	field.SetZero()
	if err := codec.Scan(stored); err != nil {
		return err
	}
	encoded, err := codec.Value()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(encoded, stored) {
		return errors.New("inserted field does not round trip")
	}
	return nil
}

// logicalValues binds a record whose fields have already passed through Scan.
func (m *Model[T]) logicalValues(row *T, args []any) {
	m.Values(row, args)
	var cols []string
	if len(m.Storage) > 0 {
		cols = m.insertColumns()
	}
	for i, value := range args {
		if cols != nil && m.Storage[cols[i]].serialized() {
			continue
		}
		args[i] = scannedArgument(value)
	}
}

// plainArgument identifies immutable built-ins without mistaking named types
// for their underlying scalars. A named type can have a pointer-only codec.
func plainArgument(value any) bool {
	switch value.(type) {
	case nil, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, string, bool:
		return true
	}
	return false
}

// scannedArgument restores the storage form of a decoded value field. A
// pointer-only Valuer without a matching Scanner must leave value fields alone.
func scannedArgument(value any) any {
	if plainArgument(value) {
		return value
	}
	if nilWriteValue(value) {
		return nil
	}
	candidate := value
	if _, ok := value.(driver.Valuer); ok {
		// sql.Null[T] scans into *T but passes T to the driver. Look for a
		// pointer-only codec on its payload without unwrapping other valuers.
		v := reflect.Indirect(reflect.ValueOf(value))
		if v.Kind() != reflect.Struct || !sqlNullable(v.Type()) || !v.Field(1).Bool() {
			return value
		}
		candidate = v.Field(0).Interface()
		if candidate == nil || nilWriteValue(candidate) {
			return nil
		}
		if _, ok := candidate.(driver.Valuer); ok {
			return value
		}
	}
	typ := reflect.TypeOf(candidate)
	if typ.Kind() == reflect.Pointer || typ.PkgPath() == "" {
		return value
	}
	ptr := reflect.PointerTo(typ)
	if !ptr.Implements(reflect.TypeFor[fieldCodec]()) {
		return value
	}
	copyValue := reflect.New(typ)
	copyValue.Elem().Set(reflect.ValueOf(candidate))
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

// requiredColumn keeps logical fields supplied by a relationship out of direct insert decoding.
func requiredColumn(required []Constraint, name string) bool {
	for _, r := range required {
		if r.Column == name {
			return true
		}
	}
	return false
}

// relationshipKey freezes a key before a lookup and its dependent writes share it.
func relationshipKey(value any) (driver.Value, error) {
	key, err := driver.DefaultParameterConverter.ConvertValue(scannedArgument(value))
	if err != nil || nullValue(key) {
		return nil, ErrScope
	}
	return ownBuffer(key), nil
}
