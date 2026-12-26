package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
)

// bindingRow represents a generated model with mixed scalar fields.
type bindingRow struct {
	ID, Owner   int64
	Title, Body string
	Active      bool
}

// bindingQuery exercises the same constructor as generated callers.
type bindingQuery struct {
	Bound[bindingRow, int64, bindingQuery]
}

// bindingConn isolates driver argument conversion from network and commit costs.
type bindingConn struct{ writeCaptureConn }

// ExecContext returns a generated key for each successful insert.
func (*bindingConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return bindingResult{}, nil
}

// bindingResult models a single generated key.
type bindingResult struct{}

// RowsAffected reports the inserted row.
func (bindingResult) RowsAffected() (int64, error) { return 1, nil }

// LastInsertId makes key publication observable to the caller.
func (bindingResult) LastInsertId() (int64, error) { return 42, nil }

// BenchmarkModelBinding separates insert dispatch and filtered SQL compilation from server latency.
func BenchmarkModelBinding(b *testing.B) {
	m := Model[bindingRow]{Name: "items", Columns: []string{"id", "owner", "title", "body", "active"}, Keys: []string{"id"},
		ID: func(r *bindingRow) *int64 { return &r.ID },
		Bind: func(r *bindingRow, d []any) {
			d[0], d[1], d[2], d[3], d[4] = &r.ID, &r.Owner, &r.Title, &r.Body, &r.Active
		},
		Values: func(r *bindingRow, d []any) { d[0], d[1], d[2], d[3] = r.Owner, r.Title, r.Body, r.Active },
	}
	start := m.PrepareQuery[int64, bindingQuery](nil)
	pool := sql.OpenDB(batchConnector{conn: &bindingConn{}})
	b.Cleanup(func() { pool.Close() })
	b.Run("insert", func(b *testing.B) {
		d := Open(pool, Config{Dialect: MySQL})
		b.ReportAllocs()
		for id := int64(1); b.Loop(); id++ {
			r := bindingRow{Owner: id, Title: "title", Body: "body", Active: true}
			if err := start(d).Insert(b.Context(), &r); err != nil || r.ID != 42 {
				b.Fatal(err, r)
			}
		}
	})
	b.Run("keySet", func(b *testing.B) {
		d := Open(pool, Config{Dialect: Postgres})
		ids := make([]int64, 64)
		for i := range ids {
			ids[i] = int64(i + 1000)
		}
		b.ReportAllocs()
		for b.Loop() {
			q := start(d).WhereIn("id", ids).Query
			if q.err != nil || len(q.filters[0].args) != len(ids) {
				b.Fatal(q.err)
			}
		}
	})
	b.Run("filteredListSQL", func(b *testing.B) {
		d := Open(pool, Config{Dialect: Postgres})
		owner := BindColumn[bindingRow, int64](&m, 1)
		active := BindColumn[bindingRow, bool](&m, 4)
		b.ReportAllocs()
		for id := int64(1); b.Loop(); id++ {
			q := start(d).Filter(active.Eq(true), owner.Gte(id)).Sort(owner.Asc()).Limit(30).Query
			if _, _, err := selectFields(b.Context(), q, d, "", false, m.Columns, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}
