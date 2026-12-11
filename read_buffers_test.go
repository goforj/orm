package orm

import (
	"math"
	"slices"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestPageCapacity bounds speculative memory independently of the caller's limit.
func TestPageCapacity(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got := pageCapacity[int64](db); got != 1 {
		t.Fatal("no limit", got)
	}
	if got := pageCapacity[int64](db.Offset(3)); got != 1 {
		t.Fatal("only offset", got)
	}
	for limit, want := range map[int]int{-1: 1, 0: 1, 1: 1, 32: 32, 128: 128, math.MaxInt: 128} {
		if got := pageCapacity[int64](db.Limit(limit)); got != want {
			t.Errorf("limit %d: got %d, want %d", limit, got, want)
		}
	}
	if got := pageCapacity[[4096]byte](db.Limit(math.MaxInt)); got != 4 {
		t.Fatal("wide model", got)
	}
	if got := pageCapacity[[32768]byte](db.Limit(math.MaxInt)); got != 1 {
		t.Fatal("oversized model", got)
	}
	type item struct{ ID int64 }
	items := Model(db, "items", "id", func(row *item) *int64 { return &row.ID })
	if err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	rows, err := items.Limit(math.MaxInt).All(t.Context())
	if err != nil || rows == nil || cap(rows) != 0 {
		t.Fatal("empty result reserved storage", cap(rows), err)
	}
	if err := db.Exec("WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 300) INSERT INTO items SELECT n FROM seq").Error; err != nil {
		t.Fatal(err)
	}
	rows, err = items.Limit(257).All(t.Context())
	if err != nil || len(rows) != 257 || rows[256].ID != 257 {
		t.Fatal("truncated page", len(rows), err)
	}
}

// TestDistinctKeys covers absent keys, zero values, shared references and composite identities.
func TestDistinctKeys(t *testing.T) {
	type key struct{ Tenant, ID int }
	a, b, zero := key{1, 2}, key{2, 2}, key{}
	ref := func(k **key) *key { return *k }
	input := []*key{nil, &a, &b, &a, nil, &zero, &b}
	got := distinctKeys(input, ref)
	if !slices.Equal(got, []any{a, b, zero}) {
		t.Fatal(got)
	}
	if got := distinctKeys([]*key{nil, nil}, ref); got != nil {
		t.Fatal("null keys allocated arguments", got)
	}
	repeated := make([]*key, 10000)
	for i := range repeated {
		repeated[i] = &a
	}
	if got := distinctKeys(repeated, ref); len(got) != 1 || cap(got) > keyBatchSize {
		t.Fatal(len(got), cap(got))
	}
}

// TestGroupRows compares sparse and dense distributions with an append-only reference.
func TestGroupRows(t *testing.T) {
	type row struct{ Owner, Position int }
	key := Column[row, int]{ref: func(r *row) *int { return &r.Owner }}
	for _, size := range []int{0, 1, 2, 5, 6, 7, 1000} {
		for _, interleaved := range []bool{true, false} {
			rows := make([]row, size)
			want := map[int][]row{0: {{0, -1}}}
			got := map[int][]row{0: {{0, -1}}}
			for i := range rows {
				if interleaved {
					rows[i].Owner = i % 2
				}
				rows[i].Position = i
				id := rows[i].Owner
				want[id] = append(want[id], rows[i])
			}
			groupRows(got, rows, key, 2)
			for k, v := range want {
				if !slices.Equal(got[k], v) {
					t.Fatalf("size %d interleaved %v key %d", size, interleaved, k)
				}
			}
		}
	}
}

// FuzzKeyGrouping checks that repeated and missing keys preserve first-seen and sibling order.
func FuzzKeyGrouping(f *testing.F) {
	f.Add([]byte{0, 1, 2, 1, 2, 2, 1, 0})
	f.Add([]byte{1, 2, 3, 4, 5, 6})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, ids []byte) {
		if len(ids) > 4096 {
			t.Skip()
		}
		type row struct {
			Owner    byte
			Position int
		}
		var wantKeys []any
		rows := make([]row, 0, len(ids))
		want := make(map[byte][]row)
		for i, id := range ids {
			if id == 0 {
				continue
			}
			if _, ok := want[id]; !ok {
				wantKeys = append(wantKeys, id)
			}
			r := row{id, i}
			rows = append(rows, r)
			want[id] = append(want[id], r)
		}
		keys := distinctKeys(ids, func(id *byte) *byte {
			if *id == 0 {
				return nil
			}
			return id
		})
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("got keys %v, want %v", keys, wantKeys)
		}
		got := make(map[byte][]row)
		groupRows(got, rows, Column[row, byte]{ref: func(r *row) *byte { return &r.Owner }}, len(keys))
		if len(got) != len(want) {
			t.Fatal("group count", len(got), len(want))
		}
		for id, expected := range want {
			if !slices.Equal(got[id], expected) {
				t.Fatalf("owner %d: got %v, want %v", id, got[id], expected)
			}
		}
	})
}
