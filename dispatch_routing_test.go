package orm

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"
)

// TestResolvedPreparedDispatch keeps cached statements separated when the resolver changes pools.
func TestResolvedPreparedDispatch(t *testing.T) {
	drivers := []*readProbe{{}, {}}
	pools := []*sql.DB{sql.OpenDB(batchConnector{conn: drivers[0]}), sql.OpenDB(batchConnector{conn: drivers[1]})}
	for _, pool := range pools {
		pool.SetMaxOpenConns(1)
		defer pool.Close()
	}
	selected := 1
	routes := 0
	db := Open(pools[0], Config{Dialect: Postgres, Resolve: func(_ context.Context, route Route) (*sql.DB, error) {
		routes++
		if route.Table != "items" {
			t.Fatal(route)
		}
		return pools[selected], nil
	}})
	db, close := db.WithStatementCache(8)
	defer close()
	model := Model[int]{Name: "items", Columns: []string{"id"}, Bind: func(row *int, dest []any) { dest[0] = row }}
	start := model.PrepareQuery[int, planQuery](nil)
	for _, index := range []int{1, 0, 1, 0} {
		selected = index
		id := routes + 1000
		if n, err := start(db).WhereID(id).Count(t.Context()); err != nil || n != int64(id) {
			t.Fatal(n, err)
		}
		if n, err := start(db).ByID(t.Context(), id); err != nil || n != id {
			t.Fatal(n, err)
		}
		if n, err := start(db).WhereID(id).Delete(t.Context()); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	if routes != 12 || len(db.prepared.items) != 6 {
		t.Fatal(routes, len(db.prepared.items))
	}
	for _, conn := range drivers {
		if conn.prepares != 3 || conn.executions != 6 || conn.direct != 0 {
			t.Fatal(conn)
		}
	}
	selected = 1
	drivers[1].fail = true
	for _, operation := range []string{"count", "find"} {
		before := drivers[1].executions
		var err error
		if operation == "count" {
			_, err = start(db).WhereID(77).Count(t.Context())
		} else {
			_, err = start(db).ByID(t.Context(), 77)
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) || drivers[1].executions != before+1 {
			t.Fatal(operation, err, drivers[1])
		}
	}
	drivers[1].fail = false
	if err := close(); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"count", "find", "delete"} {
		var err error
		switch operation {
		case "count":
			_, err = start(db).WhereID(77).Count(t.Context())
		case "find":
			_, err = start(db).ByID(t.Context(), 77)
		case "delete":
			_, err = start(db).WhereID(77).Delete(t.Context())
		}
		if !errors.Is(err, sql.ErrTxDone) {
			t.Fatal(operation, err)
		}
	}
	for _, conn := range drivers {
		if conn.closes != 3 {
			t.Fatal(conn)
		}
	}
}

// TestExecutionSelection keeps retained and synchronous executors on the same transaction and cache.
func TestExecutionSelection(t *testing.T) {
	primary, secondary := new(sql.DB), new(sql.DB)
	transaction, other := new(sql.Tx), new(sql.Tx)
	poolCache := (DB{pool: primary}).newStatements(1)
	txCache := (DB{pool: primary, tx: transaction}).newStatements(1)
	for _, tc := range []struct {
		name     string
		db       DB
		owner    executor
		cache    *statements
		preboxed bool
	}{
		{"pool", DB{pool: primary}, primary, nil, false},
		{"cached", DB{pool: primary, prepared: poolCache}, primary, poolCache, true},
		{"resolved", DB{pool: secondary, prepared: poolCache}, secondary, poolCache, false},
		{"transaction", DB{pool: primary, tx: transaction}, transaction, nil, false},
		{"pool-cache-in-transaction", DB{pool: primary, tx: transaction, prepared: poolCache}, transaction, nil, false},
		{"transaction-cache", DB{pool: primary, tx: transaction, prepared: txCache}, transaction, txCache, true},
		{"other-transaction", DB{pool: primary, tx: other, prepared: txCache}, other, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := tc.db.execution()
			if value.executor != tc.owner || value.cache != tc.cache {
				t.Fatal(value)
			}
			retained := tc.db.conn()
			if tc.cache == nil {
				if retained != tc.owner {
					t.Fatal(retained)
				}
				return
			}
			wrapped, ok := retained.(*preparedConn)
			if !ok || wrapped.executor != tc.owner || wrapped.cache != tc.cache {
				t.Fatal(retained)
			}
			if tc.preboxed && wrapped != &tc.cache.conn {
				t.Fatal("same-owner executor was reboxed")
			}
		})
	}
}
