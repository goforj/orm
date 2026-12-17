package orm

import (
	"database/sql"
	"database/sql/driver"
	"testing"
)

// nilEncodedLabel would store a sentinel if a missing field reached its encoder.
type nilEncodedLabel string

// Value distinguishes absent fields from an encoder's own nil representation.
func (label *nilEncodedLabel) Value() (driver.Value, error) {
	if label == nil {
		return "encoded-nil", nil
	}
	return "encoded-" + string(*label), nil
}

// TestNilWriteValue limits normalization to absent encoder pointers.
func TestNilWriteValue(t *testing.T) {
	for _, value := range []any{(*storedLabel)(nil), (*nilEncodedLabel)(nil)} {
		if !nilWriteValue(value) {
			t.Fatalf("missing nil encoder: %T", value)
		}
	}
	for _, value := range []any{nil, "", 0, false, []byte(nil), (*string)(nil), sql.NullString{}, new(nilEncodedLabel("west"))} {
		if nilWriteValue(value) {
			t.Fatalf("unexpected nil encoder: %T", value)
		}
	}
	m := Model[int64]{Columns: []string{"id", "label"}, ID: func(id *int64) *int64 { return id }}
	values := []any{(*nilEncodedLabel)(nil), new(nilEncodedLabel("west"))}
	if err := validateValues(m.Query(DB{}), values); err != nil || values[0] != nil {
		t.Fatal(values, err)
	}
	if got, err := driver.DefaultParameterConverter.ConvertValue(values[1]); err != nil || got != "encoded-west" {
		t.Fatal(got, err)
	}
}

// TestNilWriteValidation preserves key and scope checks after nil normalization.
func TestNilWriteValidation(t *testing.T) {
	m := Model[int64]{Columns: []string{"id", "label"}, ID: func(id *int64) *int64 { return id }}
	q := m.Query(DB{})
	q.rules = []Constraint{{Column: "label", Value: "encoded-nil"}}
	if err := validateValues(q, []any{(*nilEncodedLabel)(nil)}); err != ErrScope {
		t.Fatal(err)
	}
	m.ID = nil
	m.Keys = []string{"label"}
	if err := validateValues(m.Query(DB{}), []any{(*nilEncodedLabel)(nil)}); err == nil {
		t.Fatal("nil encoded key accepted")
	}
}
