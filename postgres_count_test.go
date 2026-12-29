package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"goforj.dev/orm/internal/pgcount"
)

// countConnector makes execution outside the optional adapter observable without a server.
type countConnector struct {
	bound error
}

// Driver returns a stable identity for the selected pool.
func (c *countConnector) Driver() driver.Driver { return c }

// Open satisfies driver.Driver for the identity returned by Driver.
func (c *countConnector) Open(string) (driver.Conn, error) { return nil, c.bound }

// Connect stops a normal driver call before it can return an ambiguous count.
func (c *countConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.bound }

// TestPostgresCountDispatch checks the actual resolved pool and the typed operand after policies run.
func TestPostgresCountDispatch(t *testing.T) {
	bound := errors.New("bound query")
	chosen := &countConnector{bound: bound}
	a := sql.OpenDB(chosen)
	defer a.Close()
	b := sql.OpenDB(&countConnector{bound: bound})
	defer b.Close()
	ctx := t.Context()
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	start := m.PrepareQuery[int, planQuery](nil)
	live := BindColumn[int, bool](&m, 1)
	db := Open(a, Config{Dialect: Postgres})
	calls := 0
	var failed error
	adapter := &pgcount.Adapter{Driver: chosen, Count: func(_ context.Context, pool *sql.DB, text string, flag bool) (int64, error) {
		calls++
		if pool != a || text != "SELECT COUNT(*) FROM \"items\" WHERE \"live\" = $1" {
			t.Fatalf("unexpected pool or statement %p %s", pool, text)
		}
		if failed != nil {
			return 0, failed
		}
		if flag {
			return 11, nil
		}
		return 7, nil
	}}
	old := pgcount.Registered.Swap(nil)
	defer pgcount.Registered.Store(old)
	expectBound := func(q Query[int]) {
		t.Helper()
		if n, err := q.Count(ctx); n != 0 || !errors.Is(err, bound) {
			t.Fatalf("want bound execution, got %d, %v", n, err)
		}
	}
	expectBound(start(db).Query.Filter(live.Eq(true)))
	pgcount.Registered.Store(adapter)
	seen := int64(-1)
	routed := Open(nil, Config{Dialect: Postgres, Resolve: Replicas(b, a, b), Hooks: Hooks{Observe: func(e Event, _ time.Duration, _ error) { seen = e.Rows }}})
	q := start(routed).Query
	for _, flag := range []bool{true, false} {
		want := int64(7)
		if flag {
			want = 11
		}
		if n, err := q.Filter(live.Eq(flag)).Count(ctx); n != want || err != nil || seen != want {
			t.Fatal(n, seen, err)
		}
		expectBound(q.Filter(live.Eq(flag)))
	}
	failed = errors.New("driver failed")
	if n, err := q.Filter(live.Eq(true)).Count(ctx); n != 0 || !errors.Is(err, failed) || seen != 0 {
		t.Fatal(n, seen, err)
	}
	failed = nil
	base := start(db).Query
	expectBound(base.Where("live = ?", true))
	expectBound(base.Filter(live.Ne(false)))
	expectBound(base.Filter(live.Eq(true), live.Eq(false)))
	expectBound(base.Filter(BindColumn[int, storedFlag](&m, 1).Eq(storedFlag(true))))
	flag := true
	expectBound(base.Filter(BindColumn[int, *bool](&m, 1).Eq(&flag)))
	expectBound(start(db.WithoutAutomaticStatementReuse()).Query.Filter(live.Eq(true)))
	cached, closeCache := db.WithStatementCache(2)
	expectBound(start(cached).Query.Filter(live.Eq(true)))
	if err := closeCache(); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []Config{
		{Dialect: SQLite},
		{Dialect: MySQL},
		{Dialect: Postgres, Logger: NewConsoleLogger(io.Discard)},
		{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) { return []Constraint{{Column: "id", Value: 1}}, nil }},
	} {
		expectBound(start(Open(a, cfg)).Query.Filter(live.Eq(true)))
	}
	if _, err := base.Filter(live.Eq(true)).Exists(ctx); !errors.Is(err, bound) {
		t.Fatal(err)
	}
	if _, err := base.Filter(live.Eq(true)).Delete(ctx); !errors.Is(err, bound) {
		t.Fatal(err)
	}
	single := base.Filter(live.Eq(true)).single
	if _, handled, _ := postgresBooleanCount(ctx, db, strings.Repeat("a", maxReadBytes+1), &single); handled {
		t.Fatal("accepted oversize SQL")
	}
	if _, handled, _ := postgresBooleanCount(ctx, db.Debug(), "", &single); handled {
		t.Fatal("debug SQL changed")
	}
	if calls != 3 {
		t.Fatalf("got %d adapter calls, want 3", calls)
	}
}
