package benchmarks

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// keyReads specifies the statement budget for unranked scalar lookups in these fixtures.
func keyReads(d gorm.Dialector, keys int) int {
	size := 2048
	if d.Name() == "sqlite" {
		size = 256
	}
	return (keys + size - 1) / size
}

// TestCollectionBatches checks that later key batches cannot overwrite earlier collections.
func TestCollectionBatches(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := treeFixture(t, d)
			rows := make([]treeNode, 513)
			for i := range rows {
				rows[i].ID = int64(i + 1)
			}
			for _, n := range []int{1, 2} {
				path := children().OrderByDesc("id")
				if n == 1 {
					path = path.Limit(n)
				}
				c.reads = 0
				if err := openTree(db).With(path).Load(t.Context(), rows); err != nil {
					t.Fatal(err)
				}
				want := keyReads(d, len(rows))
				if n == 1 {
					want = 3
				}
				if c.reads != want {
					t.Fatal(c.reads)
				}
				for _, r := range rows {
					if len(r.Children) != n {
						t.Fatal(r)
					}
					for i, child := range r.Children {
						if child.ParentID != r.ID || child.ID != 2*r.ID+treeRoots-int64(i) {
							t.Fatal(r, child)
						}
					}
				}
			}
			// An empty first batch must clear stale children without hiding the last owner.
			boundary := 2048
			if d.Name() == "sqlite" {
				boundary = 256
			}
			rows = make([]treeNode, boundary+2)
			for i := range rows[:boundary] {
				rows[i].ID = int64(10000 + i)
			}
			rows[0].Children = []treeNode{{}}
			last := rows[boundary:]
			last[0].ID, last[1].ID = 1, 1
			c.reads = 0
			if err := openTree(db).With(children()).Load(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			if c.reads != 2 || len(rows[0].Children) != 0 || len(last[0].Children) != 2 || len(last[1].Children) != 2 || last[1].Children[0].ParentID != last[0].ID {
				t.Fatal(c.reads, rows[0], last)
			}
		})
	}
}

// TestCollectionBatchFailure keeps the caller's earlier values when the final cursor cannot decode a row.
func TestCollectionBatchFailure(t *testing.T) {
	db, _ := treeDatabase(t, sqlite.Open(":memory:"))
	if err := db.Exec("INSERT INTO tree_nodes VALUES (5,1),('bad',257)").Error; err != nil {
		t.Fatal(err)
	}
	rows := make([]treeNode, 257)
	for i := range rows {
		rows[i].ID = int64(i + 1)
	}
	rows[0].Children = []treeNode{{ID: 42}}
	if err := openTree(db).With(children()).Load(t.Context(), rows); err == nil || len(rows[0].Children) != 1 || rows[0].Children[0].ID != 42 {
		t.Fatal(rows[0], err)
	}
}

// BenchmarkCollectionBatches compares one owner with multiple complete and partial key batches.
func BenchmarkCollectionBatches(b *testing.B) {
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			db, c := treeFixture(b, d)
			for _, owners := range []int{1, 257, 1024} {
				b.Run(fmt.Sprint(owners), func(b *testing.B) {
					rows := make([]treeNode, owners)
					for i := range rows {
						rows[i].ID = int64(i + 1)
					}
					q := openTree(db).With(children())
					c.reads = 0
					b.ReportAllocs()
					for b.Loop() {
						if err := q.Load(b.Context(), rows); err != nil {
							b.Fatal(err)
						}
					}
					if c.reads != b.N*keyReads(d, owners) {
						b.Fatal(c.reads)
					}
					for _, row := range rows {
						if len(row.Children) != 2 || row.Children[0].ParentID != row.ID {
							b.Fatal(row)
						}
					}
				})
			}
		})
	}
}
