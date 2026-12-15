package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestNativeCursors compares each window with the driver's native ordering of ties and nulls.
func TestNativeCursors(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			var observed []orm.Event
			cfg := orm.Config{Dialect: dialect, Hooks: orm.Hooks{Observe: func(e orm.Event, _ time.Duration, _ error) { observed = append(observed, e) }}}
			q := dashboard.Monitor{}.Query(orm.Open(pool, cfg))
			if _, err := pool.Exec("INSERT INTO monitors (name,enabled,last_status,owner_id) VALUES ('a',TRUE,'x',NULL),('b',TRUE,'x',8),('c',TRUE,'x',NULL),('d',TRUE,'x',8),('e',TRUE,'x',3),('z',FALSE,'x',8)"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec("INSERT INTO checks (monitor_id,status) VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')"); err != nil {
				t.Fatal(err)
			}
			base := q.Where("enabled = ?", true)
			m := dashboard.Monitor{}.Columns()
			for _, ordered := range []dashboard.MonitorQuery{
				base.OrderBy("owner_id").OrderByDesc("id"),
				base.OrderByDesc("owner_id").OrderBy("id"),
				base.OrderByDesc("id"),
				base.Sort(m.OwnerID.Asc().NullsFirst(), m.ID.Desc()),
				base.Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc().NullsLast()),
				base.Sort(m.OwnerID.Desc().NullsFirst(), m.ID.Asc()),
				base.Sort(m.OwnerID.Desc().NullsLast(), m.ID.Asc().NullsFirst()),
			} {
				expected, err := orm.Pluck[int64](ctx, ordered, "id")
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

// TestBinaryCursors distinguishes SQL NULL from an empty binary sort key at page boundaries.
func TestBinaryCursors(t *testing.T) {
	type item struct {
		ID      int64
		Payload []byte
	}
	model := orm.Model[item]{
		Name: "cursor_binary", Columns: []string{"id", "payload"},
		Bind: func(r *item, d []any) { d[0], d[1] = &r.ID, &r.Payload },
	}
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			blob, values := "BLOB", "(3,X''),(4,X'61'),(5,X'61')"
			if dialect == orm.Postgres {
				blob, values = "BYTEA", "(3,''),(4,'a'),(5,'a')"
			}
			if _, err := pool.Exec("CREATE TEMPORARY TABLE cursor_binary (id BIGINT PRIMARY KEY, payload " + blob + ")"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec("INSERT INTO cursor_binary VALUES (1,NULL),(2,NULL)," + values); err != nil {
				t.Fatal(err)
			}
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			checkBinaryPage[binaryPayload](t, db)
			checkBinaryPage[*binaryPayload](t, db)
			checkBinaryPage[*[]byte](t, db)
			q := model.Query(db)
			if dialect == orm.SQLite {
				minimum, err := orm.Aggregate[binaryPayload](t.Context(), q, "MIN", "payload")
				if err != nil || minimum == nil || *minimum == nil || len(*minimum) != 0 {
					t.Fatal("empty aggregate", minimum, err)
				}
				values, err := orm.RelatedAggregate[binaryPayload, int64](t.Context(), q, "id", q, "id", "MIN", "payload")
				if err != nil || len(values) != 5 || values[1] != nil || values[3] == nil || *values[3] == nil || len(*values[3]) != 0 {
					t.Fatal("empty related aggregate", values, err)
				}
			}
			for _, ordered := range []orm.Query[item]{q.OrderBy("payload").OrderBy("id"), q.OrderByDesc("payload").OrderBy("id")} {
				want, err := ordered.All(t.Context())
				if err != nil || len(want) != 5 {
					t.Fatal(want, err)
				}
				for _, row := range want {
					if (row.Payload == nil) != (row.ID <= 2) {
						t.Fatalf("unexpected payload for row %d: %#v", row.ID, row.Payload)
					}
				}
				var last *item
				for i, expected := range want {
					page, more, err := ordered.Limit(1).PageAfter(t.Context(), last)
					if err != nil || len(page) != 1 || page[0].ID != expected.ID || more != (i+1 < len(want)) {
						t.Fatalf("page %d of %v returned %v, more %v, error %v", i, want, page, more, err)
					}
					last = &page[0]
				}
			}
		})
	}
}

type binaryPayload []byte

// checkBinaryPage forces the empty BLOB to be the continuation between NULL and nonempty values.
func checkBinaryPage[B any](t *testing.T, db orm.DB) {
	t.Helper()
	type row struct {
		ID      int64
		Payload B
	}
	m := orm.Model[row]{Name: "cursor_binary", Columns: []string{"id", "payload"},
		Bind: func(r *row, d []any) { d[0], d[1] = &r.ID, &r.Payload }}
	payload := orm.BindColumn[row, B](&m, 1)
	q := m.Query(db).Sort(payload.Asc().NullsFirst()).Limit(1)
	var last *row
	for id := int64(1); id <= 5; id++ {
		rows, more, err := q.PageAfter(t.Context(), last)
		if err != nil || len(rows) != 1 || rows[0].ID != id || more != (id < 5) {
			t.Fatalf("payload %T page %d returned %v, more %v, error %v", *new(B), id, rows, more, err)
		}
		last = &rows[0]
	}
}

// TestCompoundCursor keeps each component of the membership identity in the seek predicate.
func TestCompoundCursor(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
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
	q := dashboard.Monitor{}.Query(orm.Open(new(sql.DB), orm.Config{Dialect: orm.SQLite}))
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
func (r *cursorRecord) AfterFind(context.Context, orm.DB) error { r.Status = "z"; return nil }

// TestCursorHydration captures the stored key before hooks and skips decoding the lookahead row.
func TestCursorHydration(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('first',true,'a'),('second',true,NULL),('third',true,'c')"); err != nil {
			t.Fatal(err)
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		q := dashboard.Monitor{}.Query(db).Limit(1)
		rows, more, err := q.PageAfter(ctx, nil)
		if err != nil || !more || len(rows) != 1 || rows[0].ID != 1 {
			t.Fatal(rows, more, err)
		}
		if got, more, err := q.PageAfter(ctx, &rows[0]); err == nil || more || got != nil {
			t.Fatal("second row must fail only on its own page", got, more, err)
		}
		m := orm.Model[cursorRecord]{Name: "monitors", Columns: []string{"id", "last_status"}, Bind: func(r *cursorRecord, d []any) { d[0] = &r.ID; d[1] = &r.Status }}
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
	})
}

// TestCursorValues rejects missing keys and unsupported values before invoking the database.
func TestCursorValues(t *testing.T) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.SQLite})
	type row struct {
		ID    *int64
		Other any
	}
	m := orm.Model[row]{Name: "items", Columns: []string{"id", "other"}, Bind: func(r *row, d []any) { d[0] = &r.ID; d[1] = &r.Other }}
	if _, err := m.Query(db).AllAfter(t.Context(), row{}); err == nil {
		t.Fatal("missing key")
	}
	m.Keys = []string{"other"}
	if _, err := m.Query(db).AllAfter(t.Context(), row{Other: []byte(nil)}); err == nil {
		t.Fatal("missing binary key")
	}
	if _, err := m.Query(db).OrderBy("other").AllAfter(t.Context(), row{Other: make(chan int)}); err == nil {
		t.Fatal("unsupported cursor value")
	}
}

// BenchmarkNativeBatches compares the same indexed traversal with offset and keyset pages.
func BenchmarkNativeBatches(b *testing.B) {
	pool := poolFor(b, orm.SQLite)
	if _, err := pool.Exec("WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<8192) INSERT INTO checks(monitor_id,status) SELECT i,'up' FROM seq"); err != nil {
		b.Fatal(err)
	}
	ctx := b.Context()
	q := dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).OrderBy("id")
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
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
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
	})
}
