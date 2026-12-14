package orm

import "database/sql"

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
	plain bool
}

// bind lets the scanner distinguish a typed nil BLOB from SQL NULL before database/sql copies it.
func (c *binaryColumns) bind(dest []any) {
	if c.plain {
		return
	}
	c.plain = true
	for i, field := range dest {
		if b, ok := field.(*[]byte); ok {
			dest[i] = (*binaryValue)(b)
			c.plain = false
		}
	}
}
