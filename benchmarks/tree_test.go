package benchmarks

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// treeNode has the same in-memory layout in all three readers.
type treeNode struct {
	ID, ParentID int64
	Children     []treeNode `gorm:"foreignKey:ParentID"`
}

// TableName keeps GORM's nested preload queries on the temporary fixture.
func (treeNode) TableName() string { return "tree_nodes" }

// treeQuery mirrors the generated query type for a self-referencing model.
type treeQuery struct {
	orm.Query[treeNode, int64, treeQuery]
}

// openTree shares the scalar mapping between levels of the same model.
var openTree = orm.PrepareQuery[treeQuery](func(db *gorm.DB) orm.Table[treeNode, int64] {
	t := orm.Model(db, "tree_nodes", "id", func(n *treeNode) *int64 { return &n.ID })
	orm.Field(t, "parent_id", func(n *treeNode) *int64 { return &n.ParentID })
	return t
})

// children binds one edge using the same selector as a generated WithChildren.
func children(paths ...orm.Load[treeNode, int64]) orm.Load[treeNode, int64] {
	return orm.ManyPath("Children", "parent_id", func(_ treeNode, db *gorm.DB) treeQuery { return openTree(db) },
		func(n *treeNode) *int64 { return &n.ParentID }, func(n *treeNode, rows []treeNode) { n.Children = rows }, paths...)
}

// descendants stops at the requested depth even when records form a cycle.
func descendants(depth int) orm.Load[treeNode, int64] {
	if depth < 1 {
		panic("expected a positive depth")
	}
	path := children()
	for i := 1; i < depth; i++ {
		path = children(path)
	}
	return path
}

// treeRoots puts 272 parents on the fifth hop, just over a single SQLite key batch.
const treeRoots = 17

// treeDatabase keeps the temporary graph and query counter on the same connection.
func treeDatabase(t testing.TB, d gorm.Dialector) (*gorm.DB, *readCounter) {
	t.Helper()
	db, err := gorm.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if err := db.Exec("CREATE TEMPORARY TABLE tree_nodes (id BIGINT PRIMARY KEY, parent_id BIGINT NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	c := &readCounter{DB: pool}
	db.Statement.ConnPool = c
	return db, c
}

// treeFixture numbers nodes breadth-first, including one level below the selected depth.
func treeFixture(t testing.TB, d gorm.Dialector) (*gorm.DB, *readCounter) {
	t.Helper()
	db, c := treeDatabase(t, d)
	var values []string
	for id := 1; id <= treeRoots*127; id++ {
		parent := 0
		if id > treeRoots {
			parent = (id - treeRoots + 1) / 2
		}
		values = append(values, fmt.Sprintf("(%d,%d)", id, parent))
	}
	if err := db.Exec("INSERT INTO tree_nodes VALUES " + strings.Join(values, ",")).Error; err != nil {
		t.Fatal(err)
	}
	return db, c
}

// sqlTree reads a frontier at a time and indexes each level before descending.
func sqlTree(ctx context.Context, c *readCounter, postgres bool, ids []any, depth int) (map[int64][]treeNode, error) {
	query := "SELECT id,parent_id FROM tree_nodes WHERE parent_id IN (" + strings.Repeat("?,", len(ids)-1) + "?) ORDER BY id"
	rows, err := c.QueryContext(ctx, bindSQL(query, postgres), ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make(map[int64][]treeNode, len(ids))
	var next []any
	for rows.Next() {
		var n treeNode
		if err := rows.Scan(&n.ID, &n.ParentID); err != nil {
			return nil, err
		}
		groups[n.ParentID] = append(groups[n.ParentID], n)
		if depth > 0 {
			next = append(next, n.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(next) > 0 {
		nested, err := sqlTree(ctx, c, postgres, next, depth-1)
		if err != nil {
			return nil, err
		}
		for _, nodes := range groups {
			for i := range nodes {
				nodes[i].Children = nested[nodes[i].ID]
			}
		}
	}
	return groups, nil
}

// treeReader includes path construction for every request.
func treeReader(ctx context.Context, db *gorm.DB, c *readCounter, api string, depth int) func() ([]treeNode, error) {
	switch api {
	case "sql":
		return func() ([]treeNode, error) {
			groups, err := sqlTree(ctx, c, db.Name() == "postgres", []any{0}, depth)
			return groups[0], err
		}
	case "gorm":
		return func() ([]treeNode, error) {
			var roots []treeNode
			q := db.WithContext(ctx).Where("parent_id = ?", 0).Order("id")
			path := "Children"
			for range depth {
				q = q.Preload(path, func(db *gorm.DB) *gorm.DB { return db.Order("id") })
				path += ".Children"
			}
			err := q.Find(&roots).Error
			return roots, err
		}
	case "goforj":
		return func() ([]treeNode, error) {
			return openTree(db).Where("parent_id = ?", 0).With(descendants(depth)).All(ctx)
		}
	default:
		panic(api)
	}
}

// checkTree verifies every edge, sibling order and exact stopping point without extra SQL.
func checkTree(t testing.TB, nodes []treeNode, parent int64, depth int) int {
	t.Helper()
	first, size := int64(1), treeRoots
	if parent != 0 {
		first, size = treeRoots+parent*2-1, 2
	}
	if len(nodes) != size {
		t.Fatalf("parent %d got %d children, want %d", parent, len(nodes), size)
	}
	count := len(nodes)
	for i, n := range nodes {
		if n.ID != first+int64(i) || n.ParentID != parent {
			t.Fatalf("parent %d child %d: got %d under %d", parent, i, n.ID, n.ParentID)
		}
		if depth > 0 {
			count += checkTree(t, n.Children, n.ID, depth-1)
		} else if n.Children != nil {
			t.Fatalf("loaded beyond node %d", n.ID)
		}
	}
	return count
}

// checkTreeRead verifies the number of driver calls including the last split key batch.
func checkTreeRead(t testing.TB, d gorm.Dialector, c *readCounter, read func() ([]treeNode, error), api string, depth int) (int, int) {
	t.Helper()
	c.reads = 0
	roots, err := read()
	if err != nil {
		t.Fatal(err)
	}
	want := depth + 1
	if api == "goforj" && depth == 5 && d.Name() == "sqlite" {
		want++
	}
	count := checkTree(t, roots, 0, depth)
	if c.reads != want {
		t.Fatalf("%s depth %d: got %d reads, want %d", api, depth, c.reads, want)
	}
	c.reads = 0
	return count, want
}

// TestTree verifies path sharing, batch boundaries and finite traversal around a cycle.
func TestTree(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := treeFixture(t, d)
			for _, depth := range []int{2, 3, 5} {
				for _, api := range []string{"sql", "gorm", "goforj"} {
					checkTreeRead(t, d, c, treeReader(t.Context(), db, c, api, depth), api, depth)
				}
			}
			checkTreeRead(t, d, c, func() ([]treeNode, error) {
				return openTree(db).Where("parent_id = ?", 0).With(descendants(2), descendants(5)).All(t.Context())
			}, "goforj", 5)
			if err := db.Exec("INSERT INTO tree_nodes VALUES (-1,-2),(-2,-1)").Error; err != nil {
				t.Fatal(err)
			}
			c.reads = 0
			node, err := openTree(db).With(descendants(5)).ByID(t.Context(), -1)
			if err != nil {
				t.Fatal(err)
			}
			for i := range 5 {
				if len(node.Children) != 1 || node.Children[0].ID != int64(i%2-2) {
					t.Fatalf("cycle stopped at hop %d", i)
				}
				node = node.Children[0]
			}
			if node.Children != nil || c.reads != 6 {
				t.Fatal("cycle crossed requested depth", c.reads)
			}
		})
	}
}

// BenchmarkTree compares two, three and five hops on the same binary tree.
func BenchmarkTree(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, depth := range []int{2, 3, 5} {
			for _, api := range []string{"sql", "gorm", "goforj"} {
				b.Run(fmt.Sprintf("db=%s/hops=%d/api=%s", d.Name(), depth, api), func(b *testing.B) {
					db, c := treeFixture(b, d)
					read := treeReader(b.Context(), db, c, api, depth)
					count, want := checkTreeRead(b, d, c, read, api, depth)
					b.ReportAllocs()
					for b.Loop() {
						roots, err := read()
						if err != nil || len(roots) != treeRoots {
							b.Fatal(err, len(roots))
						}
					}
					if c.reads != want*b.N {
						b.Fatal("unexpected read count", c.reads)
					}
					b.ReportMetric(float64(count), "nodes/op")
					b.ReportMetric(float64(c.reads)/float64(b.N), "reads/op")
				})
			}
		}
	}
}

// FuzzTree compares overlapping paths to an independently assembled forest, including empty branches.
func FuzzTree(f *testing.F) {
	f.Add([]byte{}, uint8(0))
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6}, uint8(4))
	f.Add([]byte{0, 0, 1, 2, 1, 0, 3, 5, 6}, uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, level uint8) {
		if len(data) > 64 {
			t.Skip()
		}
		depth := 1 + int(level%5)
		db, c := treeDatabase(t, sqlite.Open(":memory:"))
		var nodes []treeNode
		for i, b := range data {
			// Each parent precedes its children, so every generated node is reachable.
			parent := int64(int(b) % (i + 1))
			node := treeNode{ID: int64(i + 1), ParentID: parent}
			if err := db.Exec("INSERT INTO tree_nodes VALUES (?,?)", node.ID, parent).Error; err != nil {
				t.Fatal(err)
			}
			nodes = append(nodes, node)
		}
		reads := 0
		var expected func(int64, int) []treeNode
		expected = func(parent int64, hop int) []treeNode {
			reads = max(reads, hop+1)
			rows := []treeNode{}
			for _, n := range nodes {
				if n.ParentID == parent {
					if hop < depth {
						n.Children = expected(n.ID, hop+1)
					}
					rows = append(rows, n)
				}
			}
			return rows
		}
		want := expected(0, 0)
		got, err := openTree(db).Where("parent_id = ?", 0).With(children(), descendants(depth)).All(t.Context())
		if err != nil || !reflect.DeepEqual(got, want) || c.reads != reads {
			t.Fatalf("depth %d: got %+v in %d reads, want %+v in %d, err %v", depth, got, c.reads, want, reads, err)
		}
	})
}

// TestTreeAggregate checks that a nested self-reference correlates to its immediate parent.
func TestTreeAggregate(t *testing.T) {
	db, c := treeDatabase(t, sqlite.Open(":memory:"))
	if err := db.Exec("INSERT INTO tree_nodes VALUES (1,0),(2,1),(3,1),(4,2),(5,3),(6,3)").Error; err != nil {
		t.Fatal(err)
	}
	type summary struct {
		ID   int64
		Last *int64
	}
	q := openTree(db).WhereHas(children(children())).OrderBy("id")
	rows, err := orm.ProjectWith[summary](t.Context(), q, children().Max("id", "Last"))
	if err != nil || c.reads != 1 || len(rows) != 1 || rows[0].ID != 1 || rows[0].Last == nil || *rows[0].Last != 3 {
		t.Fatal(rows, c.reads, err)
	}
}
