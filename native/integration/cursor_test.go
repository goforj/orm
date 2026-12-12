package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
	"github.com/goforj/orm/native/integration/catalog"
)

// TestNativeCursors compares each window with the driver's native ordering of ties and nulls.
func TestNativeCursors(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			var observed []native.Event
			cfg := native.Config{Dialect: dialect, Hooks: native.Hooks{Observe: func(e native.Event, _ time.Duration, _ error) { observed = append(observed, e) }}}
			q := dashboard.Monitor{}.Query(native.Open(pool, cfg))
			if _, err := pool.Exec("INSERT INTO monitors (name,enabled,last_status,owner_id) VALUES ('a',TRUE,'x',NULL),('b',TRUE,'x',8),('c',TRUE,'x',NULL),('d',TRUE,'x',8),('e',TRUE,'x',3),('z',FALSE,'x',8)"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec("INSERT INTO checks (monitor_id,status) VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')"); err != nil {
				t.Fatal(err)
			}
			base := q.Where("enabled = ?", true)
			for _, ordered := range []dashboard.MonitorQuery{base.OrderBy("owner_id").OrderByDesc("id"), base.OrderByDesc("owner_id").OrderBy("id"), base.OrderByDesc("id")} {
				expected, err := native.Pluck[int64](ctx, ordered, "id")
				if err != nil || len(expected) != 5 {
					t.Fatal(expected, err)
				}
				var after *dashboard.Monitor
				for start := 0; start < len(expected); start += 2 {
					observed = nil
					rows, more, err := ordered.Limit(2).WithChecks().PageAfter(ctx, after)
					end := min(start+2, len(expected))
					if err != nil || more != (end < len(expected)) || len(rows) != end-start {
						t.Fatal(rows, more, err)
					}
					if len(observed) != 2 || observed[0].Table != "checks" || observed[0].Rows != int64(len(rows)) || observed[1].Rows != int64(len(rows)) {
						t.Fatalf("lookahead leaked %+v", observed)
					}
					for i, row := range rows {
						if row.ID != expected[start+i] || len(row.Checks) != 1 || row.Checks[0].MonitorID != row.ID {
							t.Fatal(expected, rows)
						}
					}
					after = &rows[len(rows)-1]
					tail, err := ordered.AllAfter(ctx, *after)
					if err != nil || len(tail) != len(expected)-end {
						t.Fatal(tail, err)
					}
					for i, row := range tail {
						if row.ID != expected[end+i] {
							t.Fatal(expected, tail)
						}
					}
				}
				var ids []int64
				err = ordered.Offset(1).Limit(3).Batches(ctx, 2, func(rows []dashboard.Monitor) error {
					for _, row := range rows {
						ids = append(ids, row.ID)
					}
					rows[len(rows)-1] = dashboard.Monitor{}
					return nil
				})
				if err != nil || !slices.Equal(ids, expected[1:4]) {
					t.Fatal(ids, expected, err)
				}
			}
			var seen []int64
			err := base.Batches(ctx, 2, func(rows []dashboard.Monitor) error {
				var ids []int64
				for _, row := range rows {
					ids = append(ids, row.ID)
				}
				seen = append(seen, ids...)
				_, err := base.WhereIDs(ids).Delete(ctx)
				return err
			})
			if err != nil || !slices.Equal(seen, []int64{1, 2, 3, 4, 5}) {
				t.Fatal(seen, err)
			}
			if n, err := q.Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestCompoundCursor keeps each component of the membership identity in the seek predicate.
func TestCompoundCursor(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			q := membershipQuery(t, dialect)
			want := []catalog.Membership{{AccountID: 2, TagID: "a"}, {AccountID: 2, TagID: "b"}, {AccountID: 1, TagID: "a"}, {AccountID: 1, TagID: "c"}}
			if err := q.InsertMany(ctx, want); err != nil {
				t.Fatal(err)
			}
			page := q.OrderByDesc("account_id").Limit(2)
			first, more, err := page.PageAfter(ctx, nil)
			if err != nil || !more || !slices.Equal(first, want[:2]) {
				t.Fatal(first, more, err)
			}
			second, more, err := page.PageAfter(ctx, &first[1])
			if err != nil || more || !slices.Equal(second, want[2:]) {
				t.Fatal(second, more, err)
			}
			var got []catalog.Membership
			err = q.OrderByDesc("account_id").Batches(ctx, 1, func(rows []catalog.Membership) error {
				got = append(got, rows...)
				if len(got) > len(want) {
					t.Fatal("repeated key")
				}
				return nil
			})
			if err != nil || !slices.Equal(got, want) {
				t.Fatal(got, err)
			}
		})
	}
}

// TestCursorErrors rejects ambiguous windows before they can execute a read.
func TestCursorErrors(t *testing.T) {
	ctx := t.Context()
	q := dashboard.Monitor{}.Query(native.Open(new(sql.DB), native.Config{Dialect: native.SQLite}))
	for _, bad := range []dashboard.MonitorQuery{q, q.Limit(0), q.Limit(math.MaxInt), q.Limit(1).Offset(1), q.Limit(1).OrderBy("unknown")} {
		if _, more, err := bad.PageAfter(ctx, nil); err == nil || more {
			t.Fatal("accepted invalid cursor")
		}
	}
	if _, err := q.Offset(1).AllAfter(ctx, dashboard.Monitor{}); err == nil {
		t.Fatal("accepted offset")
	}
	if err := q.Batches(ctx, 0, nil); err == nil {
		t.Fatal("accepted zero batch")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := q.Batches(cancelled, 1, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type cursorRecord struct {
	ID     int64
	Status string
}

// AfterFind simulates presentation logic changing a sort key after hydration.
func (r *cursorRecord) AfterFind(context.Context, native.DB) error { r.Status = "z"; return nil }

// TestCursorHydration captures the stored key before hooks and skips decoding the lookahead row.
func TestCursorHydration(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, native.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('first',1,'a'),('second',1,NULL),('third',1,'c')"); err != nil {
		t.Fatal(err)
	}
	db := native.Open(pool, native.Config{Dialect: native.SQLite})
	q := dashboard.Monitor{}.Query(db).Limit(1)
	rows, more, err := q.PageAfter(ctx, nil)
	if err != nil || !more || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatal(rows, more, err)
	}
	if got, more, err := q.PageAfter(ctx, &rows[0]); err == nil || more || got != nil {
		t.Fatal("second row must fail only on its own page", got, more, err)
	}
	m := native.Model[cursorRecord]{Name: "monitors", Columns: []string{"id", "last_status"}, Bind: func(r *cursorRecord, d []any) { d[0] = &r.ID; d[1] = &r.Status }}
	ordered := m.Query(db).Where("last_status IS NOT NULL").OrderBy("last_status")
	var ids []int64
	err = ordered.Batches(ctx, 1, func(rows []cursorRecord) error {
		if rows[0].Status != "z" || len(ids) > 2 {
			t.Fatal(rows)
		}
		ids = append(ids, rows[0].ID)
		return nil
	})
	if err != nil || !slices.Equal(ids, []int64{1, 3}) {
		t.Fatal(ids, err)
	}
	stop := errors.New("stop")
	if err := ordered.Batches(ctx, 1, func([]cursorRecord) error { return stop }); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := ordered.Batches(cancelCtx, 10, func([]cursorRecord) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// TestCursorValues rejects missing keys and unsupported values before invoking the database.
func TestCursorValues(t *testing.T) {
	db := native.Open(new(sql.DB), native.Config{Dialect: native.SQLite})
	type row struct {
		ID    *int64
		Other any
	}
	m := native.Model[row]{Name: "items", Columns: []string{"id", "other"}, Bind: func(r *row, d []any) { d[0] = &r.ID; d[1] = &r.Other }}
	if _, err := m.Query(db).AllAfter(t.Context(), row{}); err == nil {
		t.Fatal("missing key")
	}
	if _, err := m.Query(db).OrderBy("other").AllAfter(t.Context(), row{Other: make(chan int)}); err == nil {
		t.Fatal("unsupported cursor value")
	}
}

// BenchmarkNativeBatches compares the same indexed traversal with offset and keyset pages.
func BenchmarkNativeBatches(b *testing.B) {
	pool := poolFor(b, native.SQLite)
	if _, err := pool.Exec("WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<8192) INSERT INTO checks(monitor_id,status) SELECT i,'up' FROM seq"); err != nil {
		b.Fatal(err)
	}
	ctx := b.Context()
	q := dashboard.Check{}.Query(native.Open(pool, native.Config{Dialect: native.SQLite})).OrderBy("id")
	const size = 32
	for _, mode := range []string{"offset", "keyset"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				count := 0
				visit := func(rows []dashboard.Check) error { count += len(rows); return nil }
				if mode == "offset" {
					for {
						rows, err := q.Offset(count).Limit(size).All(ctx)
						if err != nil {
							b.Fatal(err)
						}
						if err := visit(rows); err != nil {
							b.Fatal(err)
						}
						if len(rows) < size {
							break
						}
					}
				} else if err := q.Batches(ctx, size, visit); err != nil {
					b.Fatal(err)
				}
				if count != 8192 {
					b.Fatal(count)
				}
			}
		})
	}
}

// TestScopedPages keeps visibility predicates outside the cursor's disjunction.
func TestScopedPages(t *testing.T) {
	pool, db := catalogDB(t)
	ctx := t.Context()
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name,version,deleted_at) VALUES (1,1,'a',1,NULL),(2,2,'b',2,NULL),(3,1,'c',2,CURRENT_TIMESTAMP),(4,1,'d',2,NULL),(5,1,'e',2,NULL)"); err != nil {
		t.Fatal(err)
	}
	q := catalog.Account{}.Query(db).OrderBy("version")
	first, more, err := q.Limit(1).PageAfter(ctx, nil)
	if err != nil || !more || len(first) != 1 || first[0].ID != 1 {
		t.Fatal(first, more, err)
	}
	tail, more, err := q.Limit(2).PageAfter(ctx, &first[0])
	if err != nil || more || len(tail) != 2 || tail[0].ID != 4 || tail[1].ID != 5 {
		t.Fatal(tail, more, err)
	}
	seen := []int64{}
	err = q.Batches(ctx, 1, func(rows []catalog.Account) error {
		seen = append(seen, rows[0].ID)
		_, err := rows[0].Query(db).WhereID(rows[0].ID).Delete(ctx)
		return err
	})
	if err != nil || !slices.Equal(seen, []int64{1, 4, 5}) {
		t.Fatal(seen, err)
	}
}
