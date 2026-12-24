package orm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// Codec converts one field between its Go value and a byte representation.
// Marshal receives the non-pointer value. Unmarshal receives a pointer to a fresh value.
// Implementations must support concurrent calls and treat Marshal inputs as read-only.
type Codec interface {
	Marshal(any) ([]byte, error)
	Unmarshal([]byte, any) error
}

// JSON serializes the field before optional compression and encryption.
func (r *FieldRule) JSON() *FieldRule {
	r.storage = r.storage.JSON()
	return r
}

// Codec selects a field-specific serializer instead of JSON.
func (r *FieldRule) Codec(codec Codec) *FieldRule {
	r.storage = r.storage.Codec(codec)
	return r
}

// JSON preserves readable JSON in text and native JSON columns without other transforms.
func (f FieldStorage) JSON() FieldStorage {
	f.invalid = f.invalid || f.serialized() || f.compress || f.encrypt
	f.json = true
	return f
}

// Codec stores arbitrary serializer output in binary columns or as base64 text.
func (f FieldStorage) Codec(codec Codec) FieldStorage {
	f.invalid = f.invalid || f.serialized() || f.compress || f.encrypt || missingInput(codec)
	f.codec = codec
	return f
}

// serialized distinguishes logical Go values from driver-ready text and bytes.
func (f FieldStorage) serialized() bool { return f.json || f.codec != nil }

// plainJSON lets the database inspect untransformed JSON documents.
func (f FieldStorage) plainJSON() bool { return f.json && !f.compress && !f.encrypt }

// marshal preserves SQL NULL separately from non-nil empty maps and slices.
func (f FieldStorage) marshal(value any) ([]byte, error) {
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		if f.goType != nil && !nullableValue(f.goType.Kind()) {
			return nil, fmt.Errorf("cannot assign NULL to %s", f.goType)
		}
		return nil, nil
	}
	if typ := f.goType; typ != nil && v.Type() != typ {
		switch {
		case v.Type().AssignableTo(typ):
			// Restore named slice and map methods before dispatching the codec.
			if typ.Kind() != reflect.Interface {
				field := reflect.New(typ).Elem()
				field.Set(v)
				v = field
			}
		case typ.Kind() == reflect.Pointer && v.Type().AssignableTo(typ.Elem()):
			// Set takes T for nullable *T columns.
			ptr := reflect.New(typ.Elem())
			ptr.Elem().Set(v)
			v = ptr
		default:
			return nil, fmt.Errorf("expected %s, got %s", typ, v.Type())
		}
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		if v.IsNil() {
			return nil, nil
		}
	}
	if f.json {
		// Interface values are not addressable. Match encoding/json on a field
		// of a model pointer, including methods on nested value fields.
		if v.Kind() != reflect.Pointer {
			ptr := reflect.New(v.Type())
			ptr.Elem().Set(v)
			v = ptr
		}
		return json.Marshal(v.Interface())
	}
	data, err := f.codec.Marshal(reflect.Indirect(v).Interface())
	if err != nil {
		return nil, err
	}
	// A provider may return a view of its input. Later stages can edit their buffers.
	return append([]byte{}, data...), nil
}

// nullableValue identifies Go destinations that distinguish SQL NULL from empty collections.
func nullableValue(kind reflect.Kind) bool {
	return kind == reflect.Map || kind == reflect.Slice || kind == reflect.Pointer || kind == reflect.Interface
}

// unmarshal publishes only fully decoded values and never merges maps into old rows.
func (f FieldStorage) unmarshal(data []byte, present bool, target any) error {
	dst := reflect.ValueOf(target)
	if dst.Kind() != reflect.Pointer || dst.IsNil() {
		return errors.New("orm: expected a writable codec destination")
	}
	dst = dst.Elem()
	if !present {
		if nullableValue(dst.Kind()) {
			dst.SetZero()
			return nil
		}
		return fmt.Errorf("orm: cannot scan NULL into %s", dst.Type())
	}
	tmp := reflect.New(dst.Type())
	if f.json {
		// Dynamic destinations otherwise round large IDs through float64 on Save.
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(tmp.Interface()); err != nil {
			return fmt.Errorf("decode JSON: %w", err)
		}
		if len(bytes.Trim(data[decoder.InputOffset():], " \t\r\n")) != 0 {
			return errors.New("decode JSON: unexpected trailing content")
		}
	} else {
		ptr := tmp
		if dst.Kind() == reflect.Pointer {
			ptr = reflect.New(dst.Type().Elem())
			tmp.Elem().Set(ptr)
		}
		if want := f.goType; want != nil {
			if want.Kind() == reflect.Pointer {
				want = want.Elem()
			}
			if ptr.Elem().Type() != want {
				return fmt.Errorf("orm: codec expects *%s, got %s", want, ptr.Type())
			}
		}
		if err := f.codec.Unmarshal(data, ptr.Interface()); err != nil {
			return fmt.Errorf("unmarshal: %w", err)
		}
	}
	dst.Set(tmp.Elem())
	return nil
}
