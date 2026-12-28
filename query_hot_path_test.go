package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"
)

// TestAggregateResultOwnership keeps the scanned count stable across hooks and pooled events.
func TestAggregateResultOwnership(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id"}}
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	var observations []Event
	var outcomes []error
	rejected := errors.New("rejected after scan")
	db := Open(pool, Config{Dialect: Postgres, Hooks: Hooks{
		Before: func(_ context.Context, _ DB, event Event) error {
			if event.Rows != 0 {
				t.Fatal("prior count leaked into next query", event)
			}
			return nil
		},
		After: func(_ context.Context, _ DB, event Event) error {
			if event.Rows == 42 {
				return rejected
			}
			return nil
		},
		Observe: func(event Event, _ time.Duration, err error) {
			observations = append(observations, event)
			outcomes = append(outcomes, err)
		},
	}})
	q := model.Query(db)
	if n, err := q.Where("id = ?", 8).Count(t.Context()); err != nil || n != 8 {
		t.Fatal(n, err)
	}
	if n, err := q.Where("id = ?", 42).Count(t.Context()); !errors.Is(err, rejected) || n != 0 {
		t.Fatal(n, err)
	}
	if found, err := q.Where("id = ?", nil).Exists(t.Context()); err != nil || found {
		t.Fatal(found, err)
	}
	if n, err := q.Where("id = ?", "bad count").Count(t.Context()); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	if found, err := q.Where("id = ?", 1).Exists(t.Context()); err != nil || !found {
		t.Fatal(found, err)
	}
	if len(observations) != 5 {
		t.Fatal(observations)
	}
	if outcomes[0] != nil || outcomes[1] != rejected || outcomes[2] != nil || outcomes[3] == nil || outcomes[4] != nil {
		t.Fatal(outcomes)
	}
	for i, want := range []int64{8, 42, 0, 0, 1} {
		if got := observations[i]; got.Operation != "aggregate" || got.Rows != want {
			t.Fatal(i, got, want)
		}
	}
}

// TestCompactBindingLifetime guards nested reads and log records that outlive
// the private operation buffer, including a nil comparison that matches no rows.
func TestCompactBindingLifetime(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id"}}
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	var records [][]any
	handler := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "args" {
			records = append(records, a.Value.Any().([]any))
		}
		return a
	}})
	logger := NewLogger(slog.New(handler))
	logger.ShowArgs = true
	start := model.PrepareQuery[int, planQuery](nil)
	child := start(Open(pool, Config{Dialect: Postgres, Logger: logger})).WhereID(313)
	nested := func(ctx context.Context, _ Event) (context.Context, func(Event, time.Duration, bool)) {
		return ctx, func(_ Event, _ time.Duration, _ bool) {
			if n, err := child.Count(ctx); err != nil || n != 313 {
				t.Error("nested count", n, err)
			}
		}
	}
	base := start(Open(pool, Config{Dialect: Postgres, Logger: logger, Observers: []Observer{nested}}))
	scope := base.WhereID(1027)
	for range 2 {
		if n, err := scope.Count(t.Context()); err != nil || n != 1027 {
			t.Fatal(n, err)
		}
		if found, err := base.Where("id = ?", nil).Exists(t.Context()); err != nil || found {
			t.Fatal(found, err)
		}
	}
	want := [][]any{{1027}, {313}, {nil}, {313}, {1027}, {313}, {nil}, {313}}
	if !reflect.DeepEqual(records, want) {
		t.Fatalf("retained log arguments %v, want %v", records, want)
	}
}

// TestAggregatePanic distinguishes a scan interrupted by logging from an after-hook failure.
func TestAggregatePanic(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id"}}
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	for _, stage := range []string{"log", "after"} {
		t.Run(stage, func(t *testing.T) {
			fail := true
			want := int64(7)
			if stage == "log" {
				want = 0
			}
			handler := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if fail && stage == "log" {
					panic(stage)
				}
				return a
			}})
			var hooks, spans int
			db := Open(pool, Config{
				Dialect: Postgres, Logger: NewLogger(slog.New(handler)),
				Hooks: Hooks{
					After: func(context.Context, DB, Event) error {
						if fail && stage == "after" {
							panic(stage)
						}
						return nil
					},
					Observe: func(event Event, _ time.Duration, err error) {
						hooks++
						if event.Rows != want || (err != nil) != fail {
							t.Error(event, err)
						}
					},
				},
				Observers: []Observer{func(ctx context.Context, initial Event) (context.Context, func(Event, time.Duration, bool)) {
					if initial.Rows != 0 {
						t.Error(initial)
					}
					return ctx, func(event Event, _ time.Duration, ok bool) {
						spans++
						if event.Rows != want || ok == fail {
							t.Error(event, ok)
						}
					}
				}},
			})
			start := model.PrepareQuery[int, planQuery](nil)
			func() {
				defer func() {
					if got := recover(); got != stage {
						t.Fatalf("panic = %v, want %s", got, stage)
					}
				}()
				start(db).WhereID(7).Count(t.Context())
			}()
			fail, want = false, 3
			if n, err := start(db).WhereID(3).Count(t.Context()); err != nil || n != want || hooks != 2 || spans != 2 {
				t.Fatal(n, err, hooks, spans)
			}
		})
	}
}

// TestPredicateScope compares each shared prefix and branch with the flat write guard.
func TestPredicateScope(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id"}}
	base := model.Query(DB{})
	for i := range 12 {
		for _, term := range []string{"all", "empty", "= ?"} {
			q := addFilter(base, predicate{op: term})
			for range 6 {
				if got, want := q.predicateScope(), filterScope(predicates(q)); got != want {
					t.Fatal(i, term, got, want)
				}
				q = addFilter(q, predicate{op: "all"})
			}
			restricted := addFilter(q, predicate{op: "= ?"})
			if got, want := restricted.predicateScope(), filterScope(predicates(restricted)); got != want {
				t.Fatal(i, term, got, want)
			}
		}
		base = addFilter(base, predicate{op: "all"})
	}
	if _, err := base.Delete(t.Context()); err == nil || err.Error() != "write requires a restrictive predicate" {
		t.Fatal("all-row delete escaped the write guard", err)
	}
}

// TestKeyFilter retains equality validation and codec snapshots on direct key lookups.
func TestKeyFilter(t *testing.T) {
	model := Model[int]{Columns: []string{"id", "tenant"}}
	base := model.Query(DB{}).Where("tenant = ?", 3)
	key := roundTripKey("first")
	single, query := model.Query(DB{}), base
	addKeyFilter(&single, "id", key)
	addKeyFilter(&query, "id", key)
	key = "changed"
	for i, q := range []Query[int]{single, query} {
		value, err := q.filters[i].args[0].(driver.Valuer).Value()
		if err != nil || value != ":first" || len(base.filters) != 1 {
			t.Fatal(value, err, base.filters)
		}
	}
	for _, column := range []string{"id", "unknown", "id OR tenant"} {
		for _, stored := range []bool{false, true} {
			if stored {
				model.Storage = map[string]FieldStorage{column: {}}
			} else {
				model.Storage = nil
			}
			if stored && column == "id" {
				got := model.Query(DB{})
				addKeyFilter(&got, column, 1)
				if !errors.Is(got.err, errStoredExpression) || len(got.filters) != 0 {
					t.Fatal(got.err, got.filters)
				}
			}
			got := base
			addKeyFilter(&got, column, 1)
			want := base.Where(column+" = ?", 1)
			if !reflect.DeepEqual(got.filters, want.filters) || !errorsEqual(got.err, want.err) {
				t.Fatalf("%q stored=%v: %v versus %v", column, stored, got.err, want.err)
			}
		}
	}
}

// errorsEqual compares validation errors without depending on allocation identity.
func errorsEqual(a, b error) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Error() == b.Error()
}

// TestSelectTableResolution keeps resolver failures and identifier validation ahead of projection compilation.
func TestSelectTableResolution(t *testing.T) {
	failure := errors.New("table unavailable")
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		for _, name := range []string{"physical_records", "invalid.table"} {
			for _, resolveErr := range []error{nil, failure} {
				calls := 0
				d := DB{cfg: &Config{Dialect: dialect, Table: func(shard, table string) (string, error) {
					calls++
					if table != "records" {
						t.Fatal(table)
					}
					return name, resolveErr
				}}}
				model := Model[int]{Name: "records", Columns: []string{"id"}}
				text, _, err := selectFields(t.Context(), model.Query(d), d, "", false, model.Columns, nil)
				if calls != 1 {
					t.Fatal(calls)
				}
				if resolveErr != nil || !validIdentifier(name) {
					if err == nil || text != "" || resolveErr != nil && !errors.Is(err, resolveErr) {
						t.Fatal(text, err)
					}
					continue
				}
				quoted, _ := d.quote(name)
				column, _ := d.quote("id")
				if err != nil || text != "SELECT "+column+" FROM "+quoted {
					t.Fatal(text, err)
				}
			}
		}
	}
}

// TestIndexLinks preserves repeated pairs, shared targets and both key decoding failures.
func TestIndexLinks(t *testing.T) {
	type link struct{ owner, target int }
	links := []link{{1, 8}, {2, 9}, {3, 8}, {1, 8}}
	source := func(l *link) (int, error) { return l.owner, nil }
	dest := func(l *link) (int, error) { return l.target, nil }
	owners, counts, err := indexLinks(links, source, dest)
	got := make(map[int][]int)
	for target := range owners.last {
		for owner := range owners.forKey(target) {
			got[target] = append(got[target], owner)
		}
	}
	if err != nil || !reflect.DeepEqual(got, map[int][]int{8: {1, 3, 1}, 9: {2}}) ||
		!reflect.DeepEqual(counts, map[int]int{1: 2, 2: 1, 3: 1}) {
		t.Fatal(owners, counts, err)
	}
	badKey := errors.New("invalid link key")
	reject := func(*link) (int, error) { return 0, badKey }
	if _, _, err := indexLinks(links, reject, dest); !errors.Is(err, badKey) {
		t.Fatal(err)
	}
	if _, _, err := indexLinks(links, source, reject); !errors.Is(err, badKey) {
		t.Fatal(err)
	}
}

// TestStandaloneValueFilter keeps caller buffers and sibling predicates independent.
func TestStandaloneValueFilter(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id", "name"}}
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		db := DB{cfg: &Config{Dialect: dialect}}
		input := []byte("first")
		args := []any{input}
		prepared := model.PrepareQuery[int, planQuery](nil)(db).Query
		name := BindColumn[int, []byte](&model, 1)
		bases := []Query[int]{
			model.Query(db).Where("name = ?", args...),
			prepared.Where("name = ?", args...),
			prepared.Filter(name.Eq(input)),
		}
		args[0] = nil
		input[0] = 'X'
		for _, base := range bases {
			left, right := base, base
			addKeyFilter(&left, "id", 1)
			addKeyFilter(&right, "id", 2)
			for i, q := range []Query[int]{base, left, right, base} {
				_, values, err := selectFields(t.Context(), q, db, "", false, model.Columns, nil)
				want := []any{[]byte("first")}
				if i == 1 || i == 2 {
					want = append(want, i)
				}
				if err != nil || !reflect.DeepEqual(values, want) {
					t.Fatalf("%s branch %d: got %v, %v", dialect, i, values, err)
				}
			}
		}
	}
}
