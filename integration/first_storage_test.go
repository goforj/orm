package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"goforj.dev/orm"
)

// firstStorageRow retains the scan storage to expose reuse between single-row reads.
type firstStorageRow struct {
	Values [9]int64
	Self   *firstStorageRow
	Dest   []any
	reject bool
}

var errFirstStorageReject = errors.New("reject first storage row")

// AfterFind rejects a hydrated row before it can escape to the caller.
func (r *firstStorageRow) AfterFind(context.Context, orm.DB) error {
	if r.reject {
		return errFirstStorageReject
	}
	return nil
}

// TestFirstStorageOwnership covers inline and overflow destinations on real SQLite rows.
func TestFirstStorageOwnership(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	for _, statement := range []string{
		"CREATE TEMPORARY TABLE first_storage(id INTEGER PRIMARY KEY,a INTEGER,b INTEGER,c INTEGER,d INTEGER,e INTEGER,f INTEGER,g INTEGER,h INTEGER)",
		"INSERT INTO first_storage VALUES(1,1,1,1,1,1,1,1,1),(2,2,2,2,2,2,2,2,2)",
	} {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, width := range []int{1, 8, 9} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			calls, reject := 0, false
			m := orm.Model[firstStorageRow]{
				Name:    "first_storage",
				Columns: []string{"id", "a", "b", "c", "d", "e", "f", "g", "h"}[:width],
				ID:      func(r *firstStorageRow) *int64 { return &r.Values[0] },
				Bind: func(r *firstStorageRow, dest []any) {
					if len(dest) != width || cap(dest) != width {
						t.Fatalf("destination length %d and capacity %d, want %d", len(dest), cap(dest), width)
					}
					calls++
					r.Self, r.Dest, r.reject = r, dest, reject
					for i := range dest {
						dest[i] = &r.Values[i]
					}
				},
			}
			q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
			a, err := q.OrderBy("id").First(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			b, err := q.ByID(t.Context(), 2)
			if err != nil || calls != 2 || a.Self == b.Self || &a.Dest[0] == &b.Dest[0] {
				t.Fatal("reads share storage", calls, err)
			}
			for index, row := range []firstStorageRow{a, b} {
				for i := 0; i < width; i++ {
					if row.Values[i] != int64(index+1) || row.Self.Values[i] != row.Values[i] || row.Dest[i] != &row.Self.Values[i] {
						t.Fatalf("row %d column %d lost retained storage", index, i)
					}
				}
			}
			for _, read := range []func() (firstStorageRow, error){
				func() (firstStorageRow, error) { return q.Where("id = ?", 99).First(t.Context()) },
				func() (firstStorageRow, error) { return q.ByID(t.Context(), 99) },
				func() (firstStorageRow, error) { return q.Limit(0).First(t.Context()) },
				func() (firstStorageRow, error) { return q.Limit(0).ByID(t.Context(), 1) },
			} {
				if row, err := read(); !errors.Is(err, sql.ErrNoRows) || !reflect.DeepEqual(row, firstStorageRow{}) || calls != 2 {
					t.Fatal("empty read bound or published storage", row, calls, err)
				}
			}
			reject = true
			for _, read := range []func() (firstStorageRow, error){
				func() (firstStorageRow, error) { return q.First(t.Context()) },
				func() (firstStorageRow, error) { return q.ByID(t.Context(), 2) },
			} {
				if row, err := read(); !errors.Is(err, errFirstStorageReject) || !reflect.DeepEqual(row, firstStorageRow{}) {
					t.Fatal("hook rejection published storage", row, err)
				}
			}
		})
	}
}
