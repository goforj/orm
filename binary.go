package orm

import (
	"database/sql"
	"reflect"
)

// binaryValue retains the distinction between an empty driver byte slice and SQL NULL.
type binaryValue []byte

// Scan copies borrowed driver data before the cursor advances.
func (v *binaryValue) Scan(src any) error {
	switch raw := src.(type) {
	case nil:
		*v = nil
		return nil
	case []byte:
		// Some drivers expose an empty BLOB as a typed nil slice.
		*v = append([]byte{}, raw...)
		return nil
	case string:
		*v = []byte(raw)
		return nil
	}
	var value sql.Null[[]byte]
	if err := value.Scan(src); err != nil {
		return err
	}
	*v = value.V
	return nil
}

// binaryColumns skips the field walk after a result's first binding has ruled out BLOBs.
type binaryColumns struct {
	plain   bool
	encoded bool
}

// bind lets the scanner distinguish a typed nil BLOB from SQL NULL before database/sql copies it.
func (c *binaryColumns) bind(dest []any) {
	if c.plain {
		return
	}
	c.plain = true
	for i, field := range dest {
		switch v := field.(type) {
		case *storageTarget:
			c.encoded = true
		case *[]byte:
			dest[i] = (*binaryValue)(v)
		case *int64, *string, *bool, *float64, **int64, **string, **bool, **float64:
			continue
		default:
			slot := reflect.ValueOf(field)
			if slot.Kind() != reflect.Pointer || slot.IsNil() {
				continue
			}
			ptr := slot.Type()
			if ptr.Elem().Kind() == reflect.Pointer {
				ptr = ptr.Elem()
			}
			t := ptr.Elem()
			if t.Kind() != reflect.Slice || t.Elem() != reflect.TypeFor[byte]() || ptr.Implements(reflect.TypeFor[sql.Scanner]()) {
				continue
			}
			dest[i] = binaryTarget{slot.Elem()}
		}
		c.plain = false
	}
}

// binaryTarget gives named slices and optional binary fields the same ownership
// and NULL semantics as []byte without replacing a custom scanner.
type binaryTarget struct{ field reflect.Value }

// Scan allocates a fresh pointer only for a present value, including an empty BLOB.
func (b binaryTarget) Scan(src any) error {
	if src == nil {
		b.field.SetZero()
		return nil
	}
	var data binaryValue
	if err := data.Scan(src); err != nil {
		return err
	}
	field := b.field
	if field.Kind() == reflect.Pointer {
		field.Set(reflect.New(field.Type().Elem()))
		field = field.Elem()
	}
	field.SetBytes(data)
	return nil
}
