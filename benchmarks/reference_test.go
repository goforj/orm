package benchmarks

import (
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// edge represents a previously loaded row that can request its parent and siblings.
type edge struct {
	ID, ParentID int64
	Parent       *treeNode
}

// edgeQuery mirrors generated queries for the inverse side of the tree.
type edgeQuery struct {
	orm.Query[edge, int64, edgeQuery]
}

// openEdges maps the incoming key without a separate relationship registry.
var openEdges = orm.PrepareQuery[edgeQuery](func(db *gorm.DB) orm.Table[edge, int64] {
	t := orm.Model(db, "tree_nodes", "id", func(r *edge) *int64 { return &r.ID })
	orm.Field(t, "parent_id", func(r *edge) *int64 { return &r.ParentID })
	return t
})

// parentPath includes siblings only when the caller requests them.
func parentPath(paths ...orm.Load[treeNode, int64]) orm.Load[edge, int64] {
	return orm.ParentPath[edge, int64]("Parent", "parent_id",
		func(_ treeNode, db *gorm.DB) treeQuery { return openTree(db) },
		func(r *edge) *int64 { return &r.ParentID },
		func(r *edge, p *treeNode) { r.Parent = p }, paths...)
}

// BenchmarkReferences measures one parent read per distinct key batch, with and without descendants.
func BenchmarkReferences(b *testing.B) {
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			db, c := treeFixture(b, d)
			for _, tc := range []struct {
				name        string
				path        orm.Load[edge, int64]
				keys, reads int
			}{
				{"shared", parentPath(), 1, 1},
				{"distinct", parentPath(), 1024, keyReads(d, 1024)},
				{"nested", parentPath(children()), 1024, 2 * keyReads(d, 1024)},
			} {
				b.Run(tc.name, func(b *testing.B) {
					rows := make([]edge, 2048)
					for i := range rows {
						rows[i] = edge{ID: int64(i + 1), ParentID: int64(1 + i%tc.keys)}
					}
					q := openEdges(db).With(tc.path)
					c.reads = 0
					b.ReportAllocs()
					for b.Loop() {
						if err := q.Load(b.Context(), rows); err != nil {
							b.Fatal(err)
						}
					}
					if c.reads != tc.reads*b.N {
						b.Fatal(c.reads, b.N)
					}
					for i, r := range rows {
						if r.Parent == nil || r.Parent.ID != r.ParentID || r.Parent != rows[i%tc.keys].Parent {
							b.Fatal(i, r)
						}
						if tc.name == "nested" && len(r.Parent.Children) != 2 {
							b.Fatal(i, r.Parent)
						}
					}
				})
			}
		})
	}
}

// TestReferenceBatches checks identity sharing, nested siblings and failed reload isolation.
func TestReferenceBatches(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := treeFixture(t, d)
			rows := make([]edge, 514)
			for i := range rows {
				rows[i].ParentID = int64(i%257 + 1)
			}
			ctx := t.Context()
			q := openEdges(db)
			if err := q.With(parentPath()).Load(ctx, rows); err != nil {
				t.Fatal(err)
			}
			if c.reads != keyReads(d, 257) {
				t.Fatal(c.reads)
			}
			for i, r := range rows {
				if r.Parent == nil || r.Parent.ID != r.ParentID || r.Parent != rows[i%257].Parent || r.Parent.Children != nil {
					t.Fatal(i, r)
				}
			}
			if err := q.With(parentPath().Where("id = ?", 1)).Load(ctx, rows); err != nil {
				t.Fatal(err)
			}
			for i, r := range rows {
				if (r.Parent != nil) != (r.ParentID == 1) {
					t.Fatal(i, r)
				}
			}
			first := rows[0].Parent
			rows[256].ParentID = 99999
			if err := q.With(parentPath()).Load(ctx, rows); err == nil || rows[0].Parent != first {
				t.Fatal("missing parent", err)
			}
			rows[256].ParentID = 257
			c.reads = 0
			if err := q.With(parentPath(children())).Load(ctx, rows); err != nil {
				t.Fatal(err)
			}
			if c.reads != 2*keyReads(d, 257) {
				t.Fatal(c.reads)
			}
			for i, r := range rows {
				if r.Parent == nil || r.Parent.ID != r.ParentID || r.Parent != rows[i%257].Parent || len(r.Parent.Children) != 2 {
					t.Fatal(i, r)
				}
				for _, child := range r.Parent.Children {
					if child.ParentID != r.ParentID {
						t.Fatal(i, child)
					}
				}
			}
		})
	}
}
