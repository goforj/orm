package orm

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
)

// roundTripKey exercises conversion failures before publishing a decoded key.
type roundTripKey string

// Scan rejects malformed storage and returns a decoded key.
func (k *roundTripKey) Scan(src any) error {
	raw := src.(string)
	if raw == "bad" {
		return errors.New("invalid stored key")
	}
	*k = roundTripKey(raw[1:])
	return nil
}

// Value can fail or encode a different physical identity.
func (k *roundTripKey) Value() (driver.Value, error) {
	if *k == "error" {
		return nil, errors.New("invalid decoded key")
	}
	return ":" + string(*k), nil
}

// TestAssignedCodecErrors ensures malformed keys never reach a database call or escape a failed insert.
func TestAssignedCodecErrors(t *testing.T) {
	m := Model[roundTripKey]{Columns: []string{"id"}, InsertColumns: []string{"id"}, Bind: func(r *roundTripKey, d []any) { d[0] = r }}
	for _, raw := range []roundTripKey{"bad", ":error", "!changed"} {
		rows := []roundTripKey{":first", raw}
		if err := m.Query(DB{}).InsertMany(t.Context(), rows); err == nil || rows[0] != ":first" || rows[1] != raw {
			t.Fatal(rows, err)
		}
	}
	m.InsertColumns = []string{}
	if fields, ids := m.insertDecoder(nil); fields != nil || ids != nil {
		t.Fatal("omitted field selected for decoding")
	}
}

// TestDefaultInsertShape protects assigned identities and forbids a partial multi-row command.
func TestDefaultInsertShape(t *testing.T) {
	m := Model[int64]{Columns: []string{"id"}}
	if _, err := insertInto(&m, DB{}, "items", 1, ""); err == nil {
		t.Fatal("omitted assigned identity")
	}
	m.ID = func(id *int64) *int64 { return id }
	if _, err := insertInto(&m, DB{}, "items", 2, ""); err == nil {
		t.Fatal("accepted ambiguous batch")
	}
}

// TestFilterPrefixOwnership checks placeholder order and reuse across branches built concurrently.
func TestFilterPrefixOwnership(t *testing.T) {
	m := Model[int64]{Name: "items", Columns: []string{"id"}}
	id := BindNumberColumn[int64, int64](&m, 0)
	q := m.Query(DB{cfg: &Config{Dialect: Postgres}})
	for i := range 128 {
		q = q.Filter(id.Gt(int64(i)))
	}
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			branch := q.Filter(id.NotIn()).Where("id < ?", int64(200+i))
			terms := predicates(branch)
			if len(terms) != 129 || len(predicates(q)) != 128 {
				t.Fatal(len(terms))
			}
			for j, p := range terms[:128] {
				if p.args[0] != int64(j) {
					t.Fatal(j, p.args)
				}
			}
			if terms[128].args[0] != int64(200+i) {
				t.Fatal(terms[128].args)
			}
		})
	}
}

// binaryCode reuses its destination when decoding a prefixed binary column.
type binaryCode []byte

// Scan strips the marker into any available buffer.
func (c *binaryCode) Scan(src any) error {
	*c = append((*c)[:0], src.([]byte)[1:]...)
	return nil
}

// Value restores the marker for comparisons.
func (c *binaryCode) Value() (driver.Value, error) {
	return append([]byte{':'}, *c...), nil
}

// TestInsertBufferOwnership keeps failed batch decoding out of the original input.
func TestInsertBufferOwnership(t *testing.T) {
	m := Model[binaryCode]{Columns: []string{"id"}, InsertColumns: []string{"id"}, Bind: func(r *binaryCode, d []any) { d[0] = r }}
	rows := []binaryCode{binaryCode(":first"), binaryCode("!bad")}
	if err := m.Query(DB{}).InsertMany(t.Context(), rows); err == nil || string(rows[0]) != ":first" || string(rows[1]) != "!bad" {
		t.Fatal(rows, err)
	}
}
