package orm

import (
	"context"
	"database/sql"
	"testing"
)

// TestScalarPreparedPools keeps aggregate cache entries scoped to the resolved pool.
func TestScalarPreparedPools(t *testing.T) {
	first, second := &readProbe{}, &readProbe{}
	a := sql.OpenDB(batchConnector{conn: first})
	defer a.Close()
	b := sql.OpenDB(batchConnector{conn: second})
	defer b.Close()
	db := Open(a, Config{Dialect: Postgres, Resolve: func(_ context.Context, route Route) (*sql.DB, error) {
		if route.Shard == "second" {
			return b, nil
		}
		return a, nil
	}})
	cached, closeCache := db.WithStatementCache(2)
	defer closeCache()
	m := Model[int]{Name: "items", Columns: []string{"id"}}
	start := m.PrepareQuery[int, planQuery](nil)
	id := BindColumn[int, int](&m, 0)
	for i, shard := range []string{"first", "second", "second", "first"} {
		if n, err := start(cached.Shard(shard)).Filter(id.Eq(i + 1)).Count(t.Context()); err != nil || n != int64(i+1) {
			t.Fatal(n, err)
		}
	}
	if err := closeCache(); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*readProbe{first, second} {
		if conn.prepares != 1 || conn.executions != 2 || conn.direct != 0 || conn.closes != 1 {
			t.Fatalf("unexpected aggregate pool usage: %+v", conn)
		}
	}
	if n, err := start(db).Filter(id.Eq(9)).Count(t.Context()); err != nil || n != 9 || first.direct != 1 {
		t.Fatal(n, err, first.direct)
	}
}
