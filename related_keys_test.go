package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"slices"
	"testing"
)

// relatedKeyChild models a shared inverse relationship target.
type relatedKeyChild struct {
	ID   int64
	Name string
}

// relatedKeyParent makes several rows refer to the same target.
type relatedKeyParent struct {
	TargetID int64
	Children []relatedKeyChild
}

// relatedKeyConn isolates relationship hydration from server latency.
type relatedKeyConn struct {
	cacheConn
	targets, arguments int
	record             func([]driver.NamedValue)
}

// QueryContext records the actual parameter count submitted to the driver.
func (c *relatedKeyConn) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	c.arguments = len(args)
	if c.record != nil {
		c.record(args)
	}
	return &relatedKeyRows{remaining: c.targets}, nil
}

// relatedKeyRows emits one row per visible target, regardless of repeated IN operands.
type relatedKeyRows struct{ remaining int }

// Columns matches the target mapping used by the relationship.
func (*relatedKeyRows) Columns() []string { return []string{"id", "name"} }

// Close has no resources beyond the cursor itself.
func (*relatedKeyRows) Close() error { return nil }

// Next emits the same deterministic target set for every request.
func (r *relatedKeyRows) Next(dest []driver.Value) error {
	if r.remaining == 0 {
		return io.EOF
	}
	r.remaining--
	dest[0], dest[1] = int64(1000+r.remaining), "target"
	return nil
}

// relatedKeyFixture builds the same generated inverse mapping for every measurement.
func relatedKeyFixture(count, distinct int) ([]relatedKeyParent, *Model[relatedKeyParent], Path[relatedKeyParent, relatedKeyChild], *relatedKeyConn, *sql.DB, DB) {
	parents := make([]relatedKeyParent, count)
	for i := range parents {
		parents[i].TargetID = int64(1000 + i*distinct/count)
	}
	source := &Model[relatedKeyParent]{Name: "parents", Columns: []string{"target_id"}, Bind: func(p *relatedKeyParent, dest []any) { dest[0] = &p.TargetID }}
	target := &Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(c *relatedKeyChild, dest []any) { dest[0], dest[1] = &c.ID, &c.Name }}
	path := Related(target, "id", func(p *relatedKeyParent) *int64 { return &p.TargetID }, func(c *relatedKeyChild) *int64 { return &c.ID }, func(p *relatedKeyParent, rows []relatedKeyChild) { p.Children = rows }).OnOwner("target_id", "", "")
	conn := &relatedKeyConn{targets: distinct}
	pool := sql.OpenDB(batchConnector{conn: conn})
	return parents, source, path, conn, pool, Open(pool, Config{Dialect: Postgres})
}

// BenchmarkInverseKeys measures complete loads with shared and distinct inverse keys.
func BenchmarkInverseKeys(b *testing.B) {
	for _, distinct := range []int{1, 8, 500} {
		b.Run(fmt.Sprint(distinct), func(b *testing.B) {
			parents, model, path, _, pool, db := relatedKeyFixture(500, distinct)
			defer pool.Close()
			b.ReportAllocs()
			for b.Loop() {
				if err := path.attach(b.Context(), db, model, parents); err != nil {
					b.Fatal(err)
				}
				if len(parents[499].Children) != 1 || parents[499].Children[0].ID != parents[499].TargetID {
					b.Fatal(parents[499])
				}
			}
		})
	}
}

// TestPlainReferenceKeys excludes custom encoders and dynamically typed values.
func TestPlainReferenceKeys(t *testing.T) {
	type named int64
	for _, allowed := range []bool{plainReferenceKey[int64](), plainReferenceKey[string](), plainReferenceKey[bool](), plainReferenceKey[uint64]()} {
		if !allowed {
			t.Fatal("built-in key was excluded")
		}
	}
	for _, allowed := range []bool{plainReferenceKey[named](), plainReferenceKey[roundTripKey](), plainReferenceKey[shiftedKey](), plainReferenceKey[*int64](), plainReferenceKey[any](), plainReferenceKey[float32](), plainReferenceKey[float64](), plainReferenceKey[uintptr]()} {
		if allowed {
			t.Fatal("custom or dynamic key permitted operand removal")
		}
	}
}

// TestInverseKeyOperands keeps missing owners separate and binds a shared target only once.
func TestInverseKeyOperands(t *testing.T) {
	parents, model, _, conn, pool, db := relatedKeyFixture(6, 2)
	defer pool.Close()
	keys := []int64{1000, 1000, 0, 1001, 1000, 0}
	for i := range parents {
		parents[i].TargetID = keys[i]
	}
	target := &Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(c *relatedKeyChild, dest []any) { dest[0], dest[1] = &c.ID, &c.Name }}
	path := Related(target, "id", func(p *relatedKeyParent) *int64 {
		if p.TargetID == 0 {
			return nil
		}
		return &p.TargetID
	}, func(c *relatedKeyChild) *int64 { return &c.ID }, func(p *relatedKeyParent, rows []relatedKeyChild) { p.Children = rows }).OnOwner("target_id", "", "")
	if err := path.attach(t.Context(), db, model, parents); err != nil {
		t.Fatal(err)
	}
	if conn.arguments != 2 {
		t.Fatal("unexpected operand count", conn.arguments)
	}
	for i := range parents {
		if keys[i] == 0 {
			if len(parents[i].Children) != 0 {
				t.Fatal("missing owner gained a target", parents[i])
			}
		} else if len(parents[i].Children) != 1 || parents[i].Children[0].ID != keys[i] {
			t.Fatal(parents[i])
		}
	}
	parents[0].Children = []relatedKeyChild{{ID: -1}}
	if err := path.Limit(0).attach(t.Context(), db, model, parents); err != nil {
		t.Fatal(err)
	}
	for i := range parents {
		if parents[i].Children != nil {
			t.Fatal("zero limit did not clear the association", parents[i])
		}
	}
}

// countedReference represents a custom key whose driver binding changes on every call.
type countedReference struct{ calls *int }

// Value makes skipping a repeated operand observable at the database boundary.
func (k countedReference) Value() (driver.Value, error) {
	(*k.calls)++
	return int64(*k.calls), nil
}

// TestInverseCustomOperands preserves one Valuer call per submitted reference.
func TestInverseCustomOperands(t *testing.T) {
	calls := 0
	key := countedReference{calls: &calls}
	model := Model[countedReference]{
		Name: "items", Columns: []string{"id"},
		Bind: func(row *countedReference, dest []any) { dest[0] = row },
	}
	get := func(row *countedReference) *countedReference { return row }
	path := Related(&model, "id", get, get, func(*countedReference, []countedReference) {}).OnOwner("id", "", "")
	conn := &relatedKeyConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: Postgres})
	inputs := slices.Repeat([]countedReference{key, key, key}, 4)
	if err := path.attach(t.Context(), db, &model, inputs); err != nil {
		t.Fatal(err)
	}
	if conn.arguments != len(inputs) || calls != len(inputs) {
		t.Fatal("custom operands changed", conn.arguments, calls)
	}
}

// TestInterleavedInverseKeys checks both lookup strategies, including a second
// chunk whose first targets were already present in the preceding chunk.
func TestInterleavedInverseKeys(t *testing.T) {
	for _, distinct := range []int{2, 8, 9, 23} {
		t.Run(fmt.Sprint(distinct), func(t *testing.T) {
			parents, model, path, conn, pool, db := relatedKeyFixture(500+2*distinct, distinct)
			defer pool.Close()
			for i := range parents {
				parents[i].TargetID = 1000 + int64(distinct-1-i%distinct)
			}
			var calls int
			conn.record = func(args []driver.NamedValue) {
				offset := calls * 500
				calls++
				if len(args) != distinct {
					t.Fatalf("got %d bindings for %d targets", len(args), distinct)
				}
				for i, arg := range args {
					if arg.Ordinal != i+1 || arg.Value != parents[offset+i].TargetID {
						t.Fatalf("chunk %d operand %d = %v", calls, i, arg)
					}
				}
			}
			if err := path.attach(t.Context(), db, model, parents); err != nil {
				t.Fatal(err)
			}
			if calls != 2 {
				t.Fatal("query count", calls)
			}
			for i, p := range parents {
				if len(p.Children) != 1 || p.Children[0].ID != p.TargetID {
					t.Fatal(i, p)
				}
			}
			// Previously matched IDs must not keep stale children after a scoped read.
			conn.targets = 0
			calls = 0
			if err := path.attach(t.Context(), db, model, parents); err != nil {
				t.Fatal(err)
			}
			for i, p := range parents {
				if p.Children != nil {
					t.Fatal("stale target", i, p)
				}
			}
		})
	}
}

// TestForwardRelationshipOperands keeps operand compaction local to inverse paths.
func TestForwardRelationshipOperands(t *testing.T) {
	parents, model, _, conn, pool, db := relatedKeyFixture(24, 3)
	defer pool.Close()
	target := &Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(c *relatedKeyChild, dest []any) { dest[0], dest[1] = &c.ID, &c.Name }}
	path := Related(target, "id", func(p *relatedKeyParent) *int64 { return &p.TargetID }, func(c *relatedKeyChild) *int64 { return &c.ID }, func(p *relatedKeyParent, rows []relatedKeyChild) { p.Children = rows })
	for i := range parents {
		parents[i].TargetID = 1000 + int64(i%3)
	}
	if err := path.attach(t.Context(), db, model, parents); err != nil {
		t.Fatal(err)
	}
	if conn.arguments != len(parents) {
		t.Fatalf("got %d operands for %d parents", conn.arguments, len(parents))
	}
}

// TestReferenceArguments checks full-batch lookup collisions and nullable accessors
// against the order produced by an ordinary set of distinct keys.
func TestReferenceArguments(t *testing.T) {
	numbers := make([]int64, referenceBatch)
	names := make([]string, referenceBatch)
	for i := range numbers {
		// These keys all compete for the same integer slot.
		numbers[i] = int64(i-250) * int64(len(referenceIndex{}.offsets))
		names[i] = fmt.Sprintf("%01024d", i%131)
	}
	checkReferenceOrder(t, numbers)
	checkReferenceOrder(t, names)
	for i := range numbers {
		numbers[i] = numbers[i%31]
	}
	checkReferenceOrder(t, numbers)
	checkReferenceOrder(t, []string{"", "alpha", "", "beta", "alpha"})
	checkReferenceOrder(t, []bool{false, true, true, false})
	checkReferenceOrder(t, []uint64{0, 1, 2, 1, 0, 2, 1})
	if ids := referenceArgs([]int{1, 2, 3}, func(*int) *int { return nil }, true); len(ids) != 0 {
		t.Fatal(ids)
	}
}

// checkReferenceOrder checks that the loader captures each key before the accessor reuses its scratch value.
func checkReferenceOrder[K comparable](t *testing.T, keys []K) {
	t.Helper()
	var want []any
	seen := make(map[K]bool)
	for _, key := range keys {
		if !seen[key] {
			seen[key] = true
			want = append(want, key)
		}
	}
	var scratch K
	calls := 0
	got := referenceArgs(keys, func(p *K) *K { calls++; scratch = *p; return &scratch }, true)
	if calls != len(keys) || !slices.Equal(got, want) {
		t.Fatalf("read %d parents and got %d distinct keys, want %d parents and %d keys", calls, len(got), len(keys), len(want))
	}
}

// BenchmarkInverseKeyMiss includes a distinct-key membership query with all children filtered out.
func BenchmarkInverseKeyMiss(b *testing.B) {
	parents, model, path, conn, pool, db := relatedKeyFixture(500, 500)
	defer pool.Close()
	conn.targets = 0
	b.ReportAllocs()
	for b.Loop() {
		if err := path.attach(b.Context(), db, model, parents); err != nil {
			b.Fatal(err)
		}
		if conn.arguments != len(parents) || parents[499].Children != nil {
			b.Fatal("missing children changed the association")
		}
	}
}
