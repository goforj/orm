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

// scanDestination preserves empty binary values for models, projections and scalar reads.
func scanDestination(dest any) any {
	if bytes, ok := dest.(*[]byte); ok {
		return (*binaryValue)(bytes)
	}
	return dest
}
