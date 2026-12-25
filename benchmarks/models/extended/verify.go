package main

import (
	"context"
	"fmt"
	"slices"
)

// equalGraph compares every scalar and membership while allowing nil empty slices.
func equalGraph(a, b node) bool {
	if a.ID != b.ID || a.Name != b.Name || a.ParentID != b.ParentID || a.Status != b.Status || len(a.Children) != len(b.Children) || len(a.Targets) != len(b.Targets) {
		return false
	}
	compare := func(x, y []node) bool {
		byID := make(map[int64]node, len(x))
		for _, n := range x {
			if _, exists := byID[n.ID]; exists {
				return false
			}
			byID[n.ID] = n
		}
		for _, n := range y {
			want, ok := byID[n.ID]
			if !ok || !equalGraph(want, n) {
				return false
			}
			delete(byID, n.ID)
		}
		return len(byID) == 0
	}
	return compare(a.Children, b.Children) && compare(a.Targets, b.Targets)
}

// preflight validates complete graph outputs, projection values, and every batch path before sampling.
func preflight() error {
	ctx := context.Background()
	for _, api := range []string{"orm", "orm_sql", "sqlc", "sql"} {
		pool, cleanup, e := fixture(1)
		if e != nil {
			return e
		}
		c := newClient(api, pool)
		oracle := newClient("sql", pool)
		for _, id := range []int64{1001, 1002, 1003} {
			got, e := c.graph(ctx, id)
			if e != nil {
				cleanup()
				return e
			}
			want, e := oracle.graph(ctx, id)
			if e != nil || !equalGraph(got, want) {
				cleanup()
				return fmt.Errorf("%s graph %d differs: %v", api, id, e)
			}
		}
		got, e := c.many(ctx)
		if e != nil {
			cleanup()
			return e
		}
		want, e := oracle.many(ctx)
		if e != nil || len(got) != len(want) {
			cleanup()
			return fmt.Errorf("%s many shape differs: %v", api, e)
		}
		for i := range got {
			if !equalGraph(got[i], want[i]) {
				cleanup()
				return fmt.Errorf("%s many graph differs", api)
			}
		}
		projected, e := c.project(ctx, 1003)
		if e != nil {
			cleanup()
			return e
		}
		expected, e := oracle.project(ctx, 1003)
		if e != nil || !slices.Equal(projected, expected) {
			cleanup()
			return fmt.Errorf("%s projection differs: %v", api, e)
		}
		sequence := 0
		for _, size := range []int{100, 1000} {
			for _, op := range []string{"insert_keys", "insert_no_keys", "upsert", "update"} {
				rows, e := c.batch(ctx, op, size, sequence)
				if e == nil {
					e = verifyBatch(pool, op, size, sequence, rows)
				}
				if e != nil {
					cleanup()
					return fmt.Errorf("%s %s %d: %w", api, op, size, e)
				}
				sequence++
			}
		}
		cleanup()
	}
	return nil
}
