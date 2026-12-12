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

// TestCollectionBlocks exercises interleaved owners across multiple scan blocks on one connection.
func TestCollectionBlocks(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := treeFixture(t, d)
			if err := db.Exec("UPDATE tree_nodes SET parent_id = 1 + id % 2").Error; err != nil {
				t.Fatal(err)
			}
			q := openTree(db).With(children().OrderByDesc("id"))
			owners := []treeNode{{ID: 1}, {ID: 2}, {ID: 3, Children: []treeNode{{ID: 42}}}}
			const count = treeRoots * 127
			c.reads = 0
			if err := q.Load(t.Context(), owners); err != nil {
				t.Fatal(err)
			}
			for i, owner := range owners[:2] {
				if len(owner.Children) != (count+i)/2 {
					t.Fatal(owner.ID, len(owner.Children))
				}
				for j, row := range owner.Children {
					if row.ID != int64(count-1+i-2*j) || row.ParentID != owner.ID {
						t.Fatal(owner.ID, j, row)
					}
				}
			}
			if len(owners[2].Children) != 0 || c.reads != 1 || c.Stats().InUse != 0 {
				t.Fatal(owners[2], c.reads, c.Stats())
			}
			// A new read must be possible before the caller asks for another page.
			for page, err := range q.Batches(t.Context(), 2) {
				if err != nil || len(page) != 2 || len(page[0].Children) != count/2 || c.Stats().InUse != 0 {
					t.Fatal(err, len(page), c.Stats())
				}
				break
			}
			if c.reads != 3 {
				t.Fatal(c.reads)
			}
		})
	}
}

// TestCollectionBlockFailure keeps previously loaded values when a later block fails to scan.
func TestCollectionBlockFailure(t *testing.T) {
	db, c := treeFixture(t, sqlite.Open(":memory:"))
	if err := db.Exec("UPDATE tree_nodes SET parent_id = 1").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO tree_nodes VALUES ('bad',2)").Error; err != nil {
		t.Fatal(err)
	}
	owners := []treeNode{{ID: 1, Children: []treeNode{{ID: 42}}}, {ID: 2}}
	q := openTree(db).With(children())
	if err := q.Load(t.Context(), owners); err == nil || len(owners[0].Children) != 1 || owners[0].Children[0].ID != 42 || c.Stats().InUse != 0 {
		t.Fatal(err, len(owners[0].Children), c.Stats())
	}
	if err := db.Exec("DELETE FROM tree_nodes WHERE id='bad'").Error; err != nil {
		t.Fatal(err)
	}
	if err := q.Load(t.Context(), owners); err != nil || len(owners[0].Children) != treeRoots*127 {
		t.Fatal(err, len(owners[0].Children))
	}
}
