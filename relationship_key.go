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
