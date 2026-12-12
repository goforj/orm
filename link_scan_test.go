package orm

import (
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestScanLinks exercises interleaved owners, null keys and errors after earlier rows succeeded.
func TestScanLinks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	type link struct {
		ID             int64
		Source, Target *string
		Weight         int64
	}
	table := Model(db, "links", "id", func(r *link) *int64 { return &r.ID })
	from := Nullable(Field(table, "source", func(r *link) **string { return &r.Source }))
	to := Nullable(Field(table, "target", func(r *link) **string { return &r.Target }))
	Field(table, "weight", func(r *link) *int64 { return &r.Weight })
	const first = "SELECT 1,'a','x',1"
	for _, tc := range []struct{ name, query, want string }{
		{"interleaved", first + " UNION ALL SELECT 2,'b','y',2 UNION ALL SELECT 3,'a','z',3", ""},
		{"source", first + " UNION ALL SELECT 2,NULL,'y',2", "null join key"},
		{"target", first + " UNION ALL SELECT 2,'b',NULL,2", "null join key"},
		{"attribute", first + " UNION ALL SELECT 2,'b','y','oops'", "Scan error"},
		{"cursor", first + " UNION ALL SELECT 2,'b','y',abs(-9223372036854775808)", "overflow"},
		{"open", "SELECT * FROM missing", "no such table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groups := make(map[string][]string)
			err := scanLinks(db.Raw(tc.query), groups, from, to, 1)
			if pool.Stats().InUse != 0 {
				t.Fatal("cursor still active")
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(groups, map[string][]string{"a": {"x", "z"}, "b": {"y"}}) {
				t.Fatal(groups, err)
			}
		})
	}
}
