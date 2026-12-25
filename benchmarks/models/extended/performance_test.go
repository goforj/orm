package main

import (
	"fmt"
	"testing"
)

// BenchmarkModelOperations compares local changes on the page fixtures without changing the release report.
func BenchmarkModelOperations(b *testing.B) {
	for _, name := range []string{"find", "find_cached", "many_to_many", "upsert"} {
		b.Run(name, func(b *testing.B) {
			pool, cleanup, err := fixture(1)
			if err != nil {
				b.Fatal(err)
			}
			defer cleanup()
			c := newClient("orm", pool)
			ctx := b.Context()
			b.ReportAllocs()
			switch name {
			case "find", "find_cached":
				if name == "find_cached" {
					var closeCache func() error
					c.db, closeCache = c.db.WithStatementCache(16)
					defer closeCache()
				}
				if _, err := c.find(ctx, 1); err != nil {
					b.Fatal(err)
				}
				id := int64(1)
				for b.Loop() {
					row, err := c.find(ctx, id)
					if err != nil || row.ID != id {
						b.Fatal(row.ID, err)
					}
					id = id%1000 + 1
				}
			case "many_to_many":
				for b.Loop() {
					rows, err := c.many(ctx)
					if err != nil || len(rows) != 2 || len(rows[0].Targets) != 128 || len(rows[1].Targets) != 192 {
						b.Fatal("invalid memberships", err)
					}
				}
			case "upsert":
				for _, size := range []int{100, 1000} {
					b.Run(fmt.Sprint(size), func(b *testing.B) {
						sequence := 0
						var rows []node
						var err error
						for b.Loop() {
							sequence++
							rows, err = c.batch(ctx, "upsert", size, sequence)
							if err != nil {
								b.Fatal(err)
							}
						}
						if err := verifyBatch(pool, "upsert", size, sequence, rows); err != nil {
							b.Fatal(err)
						}
					})
				}
			}
		})
	}
}

// TestModelFixtures checks all client results even when a local replacement precludes a release report.
func TestModelFixtures(t *testing.T) {
	if err := preflight(); err != nil {
		t.Fatal(err)
	}
}
