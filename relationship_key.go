package orm

import (
	"reflect"
	"slices"
)

// referenceDecoder bridges a stored foreign key to the endpoint's logical key.
// A Go conversion between named types alone would skip the endpoint's scanner.
// The scratch binding belongs to one load or membership edit.
func referenceDecoder[T any, K comparable](m *Model[T], column string) func(*T) (K, error) {
	idx := slices.Index(m.Columns, column)
	if idx < 0 {
		return nil
	}
	fields := make([]any, len(m.Columns))
	m.Bind(new(T), fields)
	switch fields[idx].(type) {
	case *K, **K:
		return nil
	}
	if _, ok := any((*K)(nil)).(fieldCodec); !ok {
		typ := reflect.TypeOf(fields[idx])
		for typ != nil && typ.Kind() == reflect.Pointer && !typ.Implements(reflect.TypeFor[fieldCodec]()) {
			typ = typ.Elem()
		}
		if typ == nil || !typ.Implements(reflect.TypeFor[fieldCodec]()) {
			return nil
		}
	}
	return func(row *T) (K, error) {
		var zero K
		m.Bind(row, fields)
		raw, err := boundFieldValue(fields[idx])
		if err != nil || nullValue(raw) {
			return zero, ErrScope
		}
		value, err := requiredValue(reflect.TypeFor[K](), reflect.ValueOf(raw), raw)
		if err != nil {
			return zero, err
		}
		return value.Interface().(K), nil
	}
}

// scannedReferenceKeys keeps named and nullable keys on the generated accessor
// when the driver already decoded the foreign key into the endpoint type.
func scannedReferenceKeys[T any, K comparable](m *Model[T], column string, rows []T, get func(*T) *K, dest []any) (func(*T) *K, error) {
	if len(rows) == 0 {
		return get, nil
	}
	if idx := slices.Index(m.Columns, column); idx >= 0 {
		switch dest[idx].(type) {
		case *K, **K:
			return get, nil
		}
	}
	return referenceKeys(m, column, rows, get)
}

// referenceKeys preserves nullable and discriminator checks from the generated
// accessor. Decode mixed representations once before grouping or packing rows.
func referenceKeys[T any, K comparable](m *Model[T], column string, rows []T, get func(*T) *K) (func(*T) *K, error) {
	decode := referenceDecoder[T, K](m, column)
	if decode == nil {
		return get, nil
	}
	keys := make(map[*T]*K, len(rows))
	for i := range rows {
		row := &rows[i]
		if get(row) == nil {
			continue
		}
		key, err := decode(row)
		if err != nil {
			return nil, err
		}
		keys[row] = &key
	}
	return func(row *T) *K { return keys[row] }, nil
}

// linkKey keeps the generated accessor on the common path where types agree.
func linkKey[T any, K comparable](m *Model[T], column string, get func(*T) K) func(*T) (K, error) {
	if decode := referenceDecoder[T, K](m, column); decode != nil {
		return decode
	}
	return func(row *T) (K, error) { return get(row), nil }
}

// plainReferenceKey limits operand removal to built-in integer, string and Boolean keys.
// Named keys may encode identical Go values differently on successive calls.
func plainReferenceKey[K comparable]() bool {
	switch any((*K)(nil)).(type) {
	case *string, *bool, *int, *int8, *int16, *int32, *int64, *uint, *uint8, *uint16, *uint32, *uint64:
		return true
	}
	return false
}
