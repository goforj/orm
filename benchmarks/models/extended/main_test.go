package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

// TestReport validates every workload's persisted outputs and machine-readable contract.
func TestReport(t *testing.T) {
	r, e := run(1, 10)
	if e != nil {
		t.Fatal(e)
	}
	if r.SchemaVersion != 1 || len(r.Results) != 76 {
		t.Fatalf("report version=%d results=%d", r.SchemaVersion, len(r.Results))
	}
	checksums := map[string]int64{}
	seen := map[string]bool{}
	for _, row := range r.Results {
		key := fmt.Sprintf("%s/%d/%d", row.Workload, row.BatchSize, row.Workers)
		if row.Operations != 10*row.Workers || row.ReadOperations+row.WriteOperations != row.Operations || !row.Verified {
			t.Errorf("%s counters or verification: %+v", key, row)
		}
		if row.P95NS <= 0 || row.NSPerOp <= 0 || row.Throughput <= 0 || math.IsNaN(row.NSPerOp) || len(row.SampleNSPerOp) != 1 {
			t.Errorf("%s invalid metrics", key)
		}
		if seen[key] && checksums[key] != row.Checksum {
			t.Errorf("%s checksum differs by client", key)
		}
		checksums[key] = row.Checksum
		seen[key] = true
		if row.Workload == "pool_mixed" && row.WriteOperations != row.Workers {
			t.Errorf("%s mixed write fraction", key)
		}
	}
	encoded, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	var decoded report
	if e = json.Unmarshal(encoded, &decoded); e != nil {
		t.Fatal(e)
	}
}

// TestVerificationRejectsCorruption proves that success includes generated-key and value checks.
func TestVerificationRejectsCorruption(t *testing.T) {
	for _, api := range []string{"orm", "orm_sql", "sqlc", "sql"} {
		t.Run(api, func(t *testing.T) {
			pool, cleanup, e := fixture(1)
			if e != nil {
				t.Fatal(e)
			}
			defer cleanup()
			c := newClient(api, pool)
			rows, e := c.batch(t.Context(), "insert_keys", 100, 0)
			if e != nil {
				t.Fatal(e)
			}
			if e = verifyBatch(pool, "insert_keys", 100, 0, rows); e != nil {
				t.Fatal(e)
			}
			saved := rows[0].ID
			rows[0].ID = rows[1].ID
			if e = verifyBatch(pool, "insert_keys", 100, 0, rows); e == nil {
				t.Fatal("accepted duplicate or mismatched generated key")
			}
			rows[0].ID = saved
			if e = verifyBatch(pool, "insert_keys", 100, 0, rows[:99]); e == nil {
				t.Fatal("accepted missing generated key")
			}
			if _, e = pool.Exec("UPDATE nodes SET status='corrupt' WHERE id=?", saved); e != nil {
				t.Fatal(e)
			}
			if e = verifyBatch(pool, "insert_keys", 100, 0, rows); e == nil {
				t.Fatal("accepted corrupt stored value")
			}
			rows, e = c.batch(t.Context(), "insert_no_keys", 100, 1)
			if e != nil {
				t.Fatal(e)
			}
			rows[0].ID = 123
			if e = verifyBatch(pool, "insert_no_keys", 100, 1, rows); e == nil {
				t.Fatal("accepted key assignment in no-key mode")
			}
		})
	}
}

// TestEqualGraphRejectsWrongAttachment guards against equal-count relationship assembly errors.
func TestEqualGraphRejectsWrongAttachment(t *testing.T) {
	leaf := node{ID: 4, ParentID: 2}
	a := node{ID: 1, Children: []node{{ID: 2, ParentID: 1, Children: []node{leaf}}, {ID: 3, ParentID: 1}}}
	b := node{ID: 1, Children: []node{{ID: 2, ParentID: 1}, {ID: 3, ParentID: 1, Children: []node{leaf}}}}
	if equalGraph(a, b) {
		t.Fatal("accepted incorrectly attached grandchild")
	}
	if !equalGraph(node{ID: 1}, node{ID: 1, Children: []node{}}) {
		t.Fatal("nil and empty relationships differ")
	}
	b = a
	b.Children = []node{a.Children[0], a.Children[0]}
	if equalGraph(a, b) {
		t.Fatal("accepted duplicate child")
	}
}

// TestMixedPoolRepeated verifies committed worker-owned updates after sustained contention.
func TestMixedPoolRepeated(t *testing.T) {
	for _, api := range []string{"orm", "orm_sql", "sqlc", "sql"} {
		t.Run(api, func(t *testing.T) {
			r, e := measure("pool_mixed", api, 1, 8, 2, 100)
			if e != nil {
				t.Fatal(e)
			}
			if r.WriteOperations != 160 || r.ReadOperations != 1440 || !r.Verified {
				t.Fatalf("unexpected mixed counts: %+v", r)
			}
		})
	}
}

// TestCanceledContext propagates failures rather than emitting partial benchmark success.
func TestCanceledContext(t *testing.T) {
	pool, cleanup, e := fixture(1)
	if e != nil {
		t.Fatal(e)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, api := range []string{"orm", "orm_sql", "sqlc", "sql"} {
		c := newClient(api, pool)
		if _, e = c.find(ctx, 1); e == nil {
			t.Errorf("%s ignored canceled query", api)
		}
		if e = c.updateOne(ctx, 1, "bad"); e == nil {
			t.Errorf("%s ignored canceled update", api)
		}
	}
}

// TestInvalidScale rejects empty sample sets before creating a fixture.
func TestInvalidScale(t *testing.T) {
	for _, size := range [][2]int{{0, 1}, {1, 0}} {
		if _, err := run(size[0], size[1]); err == nil {
			t.Fatal("accepted empty workload")
		}
	}
}
