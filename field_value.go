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
func (m *Model[T]) insertDecoder(required []Constraint) func(*T) error {
	if m.Bind == nil {
		return nil
	}
	dest := make([]any, len(m.Columns))
	m.Bind(new(T), dest)
	var indices []int
	for i, field := range dest {
		if _, ok := field.(fieldCodec); !ok || requiredColumn(required, m.Columns[i]) {
			continue
		}
		typ := reflect.TypeOf(field)
		if typ.Kind() == reflect.Pointer && !typ.Elem().Implements(reflect.TypeFor[driver.Valuer]()) && slices.Contains(m.insertColumns(), m.Columns[i]) {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return nil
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
	}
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
	for i, value := range args {
		args[i] = scannedArgument(value)
	}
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
