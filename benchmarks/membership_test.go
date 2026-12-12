package benchmarks

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

const ownerCount = 300
const tagsPerOwner = 5

// owner uses the same destination shape for all three implementations.
type owner struct {
	ID   int64
	Tags []tag `gorm:"many2many:memberships"`
}

// tag is either shared across owners or unique to one membership.
type tag struct {
	ID   int64
	Name string
}

// membership carries the pivot identity used for ordering.
type membership struct {
	ID, OwnerID, TagID int64
}

// ownerQuery follows the generated model layout without a separate schema sync for benchmark fixtures.
type ownerQuery struct {
	orm.Query[owner, int64, ownerQuery]
}

// openOwners reuses the mapping in the same way as generated model queries.
var openOwners = orm.PrepareQuery[ownerQuery](func(db *gorm.DB) orm.Table[owner, int64] {
	return orm.Model(db, "owners", "id", func(r *owner) *int64 { return &r.ID })
})

// openTags maps only the values returned by the other implementations.
var openTags = orm.PrepareModel(func(db *gorm.DB) orm.Table[tag, int64] {
	t := orm.Model(db, "tags", "id", func(r *tag) *int64 { return &r.ID })
	orm.Field(t, "name", func(r *tag) *string { return &r.Name })
	return t
})

// openMemberships binds both sides of the join without assuming a database constraint.
var openMemberships = orm.PrepareModel(func(db *gorm.DB) orm.Table[membership, int64] {
	t := orm.Model(db, "memberships", "id", func(r *membership) *int64 { return &r.ID })
	orm.Field(t, "owner_id", func(r *membership) *int64 { return &r.OwnerID })
	orm.Field(t, "tag_id", func(r *membership) *int64 { return &r.TagID })
	return t
})

// withTags builds a fresh selector so query setup is included in the measurement.
func withTags() orm.Load[owner, int64] {
	return orm.ThroughPath("Tags",
		func(_ tag, db *gorm.DB) orm.Table[tag, int64] { return openTags(db) },
		func(_ membership, db *gorm.DB) orm.Table[membership, int64] { return openMemberships(db) },
		"owner_id", "tag_id",
		func(r *membership) *int64 { return &r.OwnerID }, func(r *membership) *int64 { return &r.TagID },
		func(r *owner, v []tag) { r.Tags = v })
}

// readCounter counts real driver calls, including GORM's implicit pivot reads.
type readCounter struct {
	*sql.DB
	reads int
}

// QueryContext intercepts the query path used by each of the three readers.
func (c *readCounter) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.reads++
	return c.DB.QueryContext(ctx, query, args...)
}

// membershipFixture uses one connection so temporary tables never leak across cases.
func membershipFixture(t testing.TB, d gorm.Dialector, unique, filtered bool) (*gorm.DB, *readCounter) {
	t.Helper()
	db, err := gorm.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMPORARY TABLE owners (id BIGINT PRIMARY KEY)")
	exec("CREATE TEMPORARY TABLE tags (id BIGINT PRIMARY KEY, name VARCHAR(8) NOT NULL)")
	exec("CREATE TEMPORARY TABLE memberships (id BIGINT PRIMARY KEY, owner_id BIGINT NOT NULL, tag_id BIGINT NOT NULL, UNIQUE(owner_id,tag_id))")
	var roots, targets, links []string
	for i := range ownerCount {
		roots = append(roots, fmt.Sprintf("(%d)", i+1))
		for j := range tagsPerOwner {
			id := i*tagsPerOwner + j + 1
			target := j + 1
			if unique {
				target = id
			}
			if unique || i == 0 {
				targets = append(targets, fmt.Sprintf("(%d,'tag%d')", target, j+1))
			}
			// Keep the final owner even though none of its targets pass the filter.
			if filtered && i == ownerCount-1 && j == 2 {
				target = tagsPerOwner + 1
				targets = append(targets, "(6,'hidden')")
			}
			links = append(links, fmt.Sprintf("(%d,%d,%d)", id, i+1, target))
		}
	}
	exec("INSERT INTO owners VALUES " + strings.Join(roots, ","))
	exec("INSERT INTO tags VALUES " + strings.Join(targets, ","))
	exec("INSERT INTO memberships VALUES " + strings.Join(links, ","))
	counter := &readCounter{DB: pool}
	db.Statement.ConnPool = counter
	return db, counter
}

// tagReader uses one SQL join or each ORM's ordinary eager loading path.
func tagReader(ctx context.Context, db *gorm.DB, c *readCounter, api string, filtered bool) func() ([]owner, error) {
	switch api {
	case "goforj":
		return func() ([]owner, error) {
			path := withTags()
			if filtered {
				path = path.Where("name = ?", "tag3")
			}
			return openOwners(db).With(path).All(ctx)
		}
	case "gorm":
		return func() ([]owner, error) {
			var rows []owner
			err := db.WithContext(ctx).Order("id").Preload("Tags", func(q *gorm.DB) *gorm.DB {
				if filtered {
					q = q.Where("name = ?", "tag3")
				}
				return q.Order("id")
			}).Find(&rows).Error
			return rows, err
		}
	case "sql":
		query := `SELECT o.id,x.tag_id,x.name FROM owners o LEFT JOIN (
			SELECT m.id,m.owner_id,m.tag_id,t.name FROM memberships m JOIN tags t ON t.id=m.tag_id`
		var args []any
		if filtered {
			query += " WHERE t.name = ?"
			args = []any{"tag3"}
		}
		query = bindSQL(query+") x ON x.owner_id=o.id ORDER BY o.id,x.id", db.Name() == "postgres")
		return func() ([]owner, error) {
			rows, err := c.QueryContext(ctx, query, args...)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var out []owner
			var id int64
			var target sql.NullInt64
			var name sql.NullString
			for rows.Next() {
				if err := rows.Scan(&id, &target, &name); err != nil {
					return nil, err
				}
				if len(out) == 0 || out[len(out)-1].ID != id {
					out = append(out, owner{ID: id, Tags: []tag{}})
				}
				if target.Valid {
					last := &out[len(out)-1]
					last.Tags = append(last.Tags, tag{ID: target.Int64, Name: name.String})
				}
			}
			return out, rows.Err()
		}
	default:
		panic("unknown benchmark API: " + api)
	}
}

// checkMemberships verifies the complete graph, including order across key batches.
func checkMemberships(t testing.TB, rows []owner, unique, filtered bool) {
	t.Helper()
	count := tagsPerOwner
	if filtered {
		count = 1
	}
	if len(rows) != ownerCount {
		t.Fatal("owner count", len(rows))
	}
	for i, r := range rows {
		if filtered && i == ownerCount-1 {
			count = 0
		}
		if r.ID != int64(i+1) || r.Tags == nil || len(r.Tags) != count {
			t.Fatal("owner", i, r)
		}
		for j, item := range r.Tags {
			pos := j + 1
			if filtered {
				pos = 3
			}
			id := pos
			if unique {
				id += i * tagsPerOwner
			}
			if item.ID != int64(id) || item.Name != fmt.Sprintf("tag%d", pos) {
				t.Fatal("target", i, j, item)
			}
		}
	}
}

// TestMemberships checks the result and statement budget for each benchmark implementation.
func TestMemberships(t *testing.T) {
	for _, d := range databaseDialects() {
		for _, shape := range []string{"shared", "unique", "filtered"} {
			t.Run(d.Name()+"/"+shape, func(t *testing.T) {
				unique, filtered := shape == "unique", shape == "filtered"
				db, c := membershipFixture(t, d, unique, filtered)
				for _, api := range []string{"sql", "gorm", "goforj"} {
					c.reads = 0
					rows, err := tagReader(t.Context(), db, c, api, filtered)()
					if err != nil {
						t.Fatal(api, err)
					}
					checkMemberships(t, rows, unique, filtered)
					targets := tagsPerOwner
					if unique {
						targets *= ownerCount
					}
					expected := map[string]int{"sql": 1, "gorm": 3, "goforj": 1 + keyReads(d, ownerCount) + keyReads(d, targets)}
					if c.reads != expected[api] {
						t.Fatal(api, "reads", c.reads)
					}
					rows[0].Tags[0].Name = "changed"
					if rows[1].Tags[0].Name == "changed" {
						t.Fatal(api, "sibling mutation")
					}
				}
			})
		}
	}
}

// BenchmarkMemberships compares 1500 links with five shared or 1500 distinct targets.
func BenchmarkMemberships(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, shape := range []string{"shared", "unique", "filtered"} {
			for _, api := range []string{"sql", "gorm", "goforj"} {
				b.Run("db="+d.Name()+"/shape="+shape+"/api="+api, func(b *testing.B) {
					unique, filtered := shape == "unique", shape == "filtered"
					db, c := membershipFixture(b, d, unique, filtered)
					fetch := tagReader(b.Context(), db, c, api, filtered)
					rows, err := fetch()
					if err != nil {
						b.Fatal(err)
					}
					checkMemberships(b, rows, unique, filtered)
					c.reads = 0
					b.ReportAllocs()
					for b.Loop() {
						rows, err = fetch()
						if err != nil || len(rows) != ownerCount {
							b.Fatal(len(rows), err)
						}
					}
					b.ReportMetric(float64(c.reads)/float64(b.N), "reads/op")
					b.ReportMetric(ownerCount, "parents/op")
				})
			}
		}
	}
}

// TestLoadMemberships checks repeated and absent owners, pivot order and failure isolation.
func TestLoadMemberships(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := membershipFixture(t, d, false, false)
			if err := db.Exec("UPDATE memberships SET id = -id WHERE owner_id = 1").Error; err != nil {
				t.Fatal(err)
			}
			rows := []owner{{ID: 1}, {ID: ownerCount + 1}, {ID: 1}, {ID: 2}}
			q := openOwners(db).With(withTags())
			if err := q.Load(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			if c.reads != 2 || rows[1].Tags == nil || len(rows[1].Tags) != 0 {
				t.Fatal("empty owner", rows[1], c.reads)
			}
			for _, i := range []int{0, 2, 3} {
				if len(rows[i].Tags) != tagsPerOwner {
					t.Fatal("tag count", rows[i])
				}
				for j, item := range rows[i].Tags {
					want := tagsPerOwner - j
					if i == 3 {
						want = j + 1
					}
					if item.ID != int64(want) {
						t.Fatal("pivot order", rows[i])
					}
				}
			}
			rows[0].Tags[0].Name = "edited"
			if rows[2].Tags[0].Name != "tag5" {
				t.Fatal("duplicate owners share slice storage")
			}
			if err := db.Exec("DELETE FROM tags WHERE id = 1").Error; err != nil {
				t.Fatal(err)
			}
			if err := q.Load(t.Context(), rows); err == nil || !strings.Contains(err.Error(), "missing join target") || rows[0].Tags[0].Name != "edited" {
				t.Fatal("dangling membership", rows, err)
			}
		})
	}
}

// TestDuplicateMembershipTarget guards hand-written bindings backed by a non-unique view.
func TestDuplicateMembershipTarget(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, stmt := range []string{
		"CREATE VIEW memberships AS SELECT 1 AS id, 1 AS owner_id, 7 AS tag_id",
		"CREATE VIEW tags AS SELECT 7 AS id, 'a' AS name UNION ALL SELECT 7, 'b'",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	rows := []owner{{ID: 1}}
	err = openOwners(db).With(withTags()).Load(t.Context(), rows)
	if err == nil || !strings.Contains(err.Error(), "duplicate join target") || rows[0].Tags != nil {
		t.Fatal(rows, err)
	}
}

// BenchmarkOwnerReport compares one projected page with attaching the same filtered counts in Go.
func BenchmarkOwnerReport(b *testing.B) {
	type identity struct{ ID int64 }
	type result struct{ ID, Matches int64 }
	for _, d := range databaseDialects() {
		for _, mode := range []string{"map", "project"} {
			b.Run(d.Name()+"/"+mode, func(b *testing.B) {
				db, c := membershipFixture(b, d, false, true)
				ctx := b.Context()
				read := func() ([]result, error) {
					q := openOwners(db).OrderBy("id")
					path := withTags().Where("name = ?", "tag3")
					if mode == "project" {
						return orm.ProjectWith[result](ctx, q, path.Count("Matches"))
					}
					owners, err := orm.Project[identity](ctx, q)
					if err != nil {
						return nil, err
					}
					counts, err := orm.RelatedCount(ctx, q, path)
					if err != nil {
						return nil, err
					}
					rows := make([]result, len(owners))
					for i, row := range owners {
						rows[i] = result{row.ID, counts[row.ID]}
					}
					return rows, nil
				}
				b.ReportAllocs()
				for b.Loop() {
					rows, err := read()
					if err != nil || len(rows) != ownerCount || rows[0] != (result{1, 1}) || rows[ownerCount-1] != (result{ownerCount, 0}) {
						b.Fatal("owner report", len(rows), err)
					}
				}
				b.ReportMetric(float64(c.reads)/float64(b.N), "queries/op")
			})
		}
	}
}

// TestMembershipScopes checks independent slices for ordered and ranked loads across owner batches.
func TestMembershipScopes(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := membershipFixture(t, d, false, false)
			for _, tc := range []struct {
				name  string
				path  orm.Load[owner, int64]
				want  []int64
				reads int
			}{
				{"ordered", withTags().OrderByDesc("name"), []int64{5, 4, 3, 2, 1}, 4},
				{"filtered", withTags().Where("id < ?", 4).OrderByDesc("name"), []int64{3, 2, 1}, 4},
				{"limited", withTags().OrderByDesc("name").Limit(2), []int64{5, 4}, 3},
				{"empty", withTags().Where("id < ?", 0).OrderBy("name"), nil, 4},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rows := make([]owner, ownerCount+1)
					for i := range rows {
						rows[i].ID = int64(i%ownerCount + 1)
					}
					c.reads = 0
					if err := openOwners(db).With(tc.path).Load(t.Context(), rows); err != nil {
						t.Fatal(err)
					}
					if c.reads != tc.reads {
						t.Fatal(c.reads, tc.reads)
					}
					for i, row := range rows {
						if row.Tags == nil || len(row.Tags) != len(tc.want) {
							t.Fatal(i, row)
						}
						for j, id := range tc.want {
							if row.Tags[j].ID != id {
								t.Fatal(i, row)
							}
						}
					}
					if len(tc.want) > 0 {
						rows[0].Tags[0].Name = "changed"
						if rows[ownerCount].Tags[0].Name == "changed" {
							t.Fatal("shared tags")
						}
					}
				})
			}
		})
	}
}

// BenchmarkMembershipScopes includes sorting and ranking costs in the end-to-end attachment comparison.
func BenchmarkMembershipScopes(b *testing.B) {
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			db, c := membershipFixture(b, d, false, false)
			for _, tc := range []struct {
				name  string
				path  orm.Load[owner, int64]
				reads int
			}{
				{"ordered", withTags().OrderByDesc("name"), 5},
				{"limited", withTags().OrderByDesc("name").Limit(2), 4},
			} {
				b.Run(tc.name, func(b *testing.B) {
					c.reads = 0
					b.ReportAllocs()
					for b.Loop() {
						rows, err := openOwners(db).With(tc.path).All(b.Context())
						if err != nil || len(rows) != ownerCount {
							b.Fatal(len(rows), err)
						}
					}
					if c.reads != tc.reads*b.N {
						b.Fatal(c.reads, b.N)
					}
				})
			}
		})
	}
}
