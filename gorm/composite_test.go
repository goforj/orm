package orm_test

import (
	"testing"

	"github.com/goforj/orm/gorm"
)

// TestCompositeMapping rejects incomplete identities before a partial key can match multiple rows.
func TestCompositeMapping(t *testing.T) {
	type pair struct{ A, B int64 }
	for _, tc := range []struct {
		name    string
		columns []string
		values  []any
	}{
		{"one column", []string{"a"}, []any{1}},
		{"duplicate column", []string{"a", "a"}, []any{1, 1}},
		{"empty column", []string{"a", ""}, []any{1, 2}},
		{"missing value", []string{"a", "b"}, []any{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted incomplete identity")
				}
			}()
			m := orm.CompositeModel(nil, "pairs", func(p *pair) pair { return *p }, func(pair) []any { return tc.values }, tc.columns...)
			m.Primary().Eq(pair{})
		})
	}
}
