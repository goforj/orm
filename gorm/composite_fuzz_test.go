package orm_test

import (
	"slices"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// FuzzCompositeFilters checks tenant grouping and SQL three-valued logic against an in-memory selection.
func FuzzCompositeFilters(f *testing.F) {
	type key struct{ tenant, local int }
	type record struct {
		tenant, local int
		score         *int
	}
	type query struct{ orm.Query[record, key, query] }
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		f.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		f.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	f.Cleanup(func() { pool.Close() })
	if err := db.Exec("CREATE TABLE entries (tenant INTEGER, local_id INTEGER, score INTEGER, PRIMARY KEY(tenant, local_id))").Error; err != nil {
		f.Fatal(err)
	}
	identity := func(r *record) key { return key{r.tenant, r.local} }
	table := orm.CompositeModel(db, "entries", identity, func(k key) []any { return []any{k.tenant, k.local} }, "tenant", "local_id")
	orm.Field(table, "tenant", func(r *record) *int { return &r.tenant })
	orm.Field(table, "local_id", func(r *record) *int { return &r.local })
	orm.Field(table, "score", func(r *record) **int { return &r.score })
	root := orm.Start(table, func(q orm.Query[record, key, query]) query { return query{q} })
	var records []record
	for tenant := range 3 {
		for id := range 4 {
			r := record{tenant: tenant, local: id}
			if id != 0 {
				score := id - 1
				r.score = &score
			}
			if err := db.Exec("INSERT INTO entries VALUES (?,?,?)", tenant, id, r.score).Error; err != nil {
				f.Fatal(err)
			}
			records = append(records, r)
		}
	}
	f.Add(byte(1), []byte{0, 5, 6, 6, 7, 9, 10, 11, 255}, []byte{0, 1, 2}, false)
	f.Add(byte(0), []byte{0, 1, 2, 3}, []byte{1, 3}, true)
	f.Add(byte(2), []byte{10}, []byte{}, true)
	f.Add(byte(0), []byte{}, []byte{}, false)
	f.Fuzz(func(t *testing.T, owner byte, codes, scores []byte, exclude bool) {
		if len(codes) > 64 || len(scores) > 12 {
			t.Skip()
		}
		tenant := int(owner % 4)
		// Reserve one missing local ID and one missing tenant to mix hits and misses.
		var keys []key
		for _, v := range codes {
			keys = append(keys, key{int(v / 5 % 4), int(v % 5)})
		}
		var values []any
		for _, v := range scores {
			if v%4 == 3 {
				values = append(values, nil)
			} else {
				values = append(values, int(v%4))
			}
		}
		var want []key
		for _, r := range records {
			k := identity(&r)
			if k.tenant != tenant || !slices.Contains(keys, k) {
				continue
			}
			match := r.score != nil && slices.Contains(values, any(*r.score))
			if exclude {
				// A nonempty NOT IN list containing NULL can never produce TRUE.
				match = len(values) == 0 || (r.score != nil && !match && !slices.Contains(values, nil))
			}
			if match {
				want = append(want, k)
			}
		}
		scoped := root.Where("tenant = ?", tenant).WhereIDs(keys)
		if exclude {
			scoped = scoped.WhereNotIn("score", values)
		} else {
			scoped = scoped.WhereIn("score", values)
		}
		clear(keys)
		clear(values)
		rows, err := scoped.All(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var got []key
		for i := range rows {
			got = append(got, identity(&rows[i]))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
}
