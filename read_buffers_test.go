package orm

import (
	"database/sql"
	"database/sql/driver"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	if n, limit := pageCapacity[int64](db); n != 0 || limit != 0 {
		t.Fatal("no limit", n, limit)
	}
	if n, limit := pageCapacity[int64](db.Offset(3)); n != 0 || limit != 0 {
		t.Fatal("only offset", n, limit)
	}
	for limit, want := range map[int][2]int{
		-1: {}, 0: {}, 1: {1, 1}, 32: {32, 32},
		128: {128, 128}, 129: {65, 129},
		524288: {128, 524288}, 524289: {128, 128},
		math.MaxInt: {128, 128},
	} {
		n, stop := pageCapacity[int64](db.Limit(limit))
		if [2]int{n, stop} != want {
			t.Errorf("limit %d: got %d, %d, want %v", limit, n, stop, want)
		}
	}
	if got, stop := pageCapacity[[4096]byte](db.Limit(math.MaxInt)); got != 4 || stop != 4 {
		t.Fatal("wide model", got, stop)
	}
	if got, stop := pageCapacity[[32768]byte](db.Limit(math.MaxInt)); got != 1 || stop != 1 {
		t.Fatal("oversized model", got, stop)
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
	if err != nil || len(rows) != 257 || cap(rows) != 257 || rows[256].ID != 257 {
		t.Fatal("truncated page", len(rows), err)
	}
	rows, err = items.Limit(math.MaxInt).All(t.Context())
	if err != nil || len(rows) != 300 || cap(rows) > 600 || rows[299].ID != 300 {
		t.Fatal("sparse page", len(rows), cap(rows), err)
	}
	rows, err = items.All(t.Context())
	if err != nil || len(rows) != 300 || rows[299].ID != 300 {
		t.Fatal("unbounded page", len(rows), err)
	}
	// Existing key batches can already occupy more than the initial reservation.
	prefix := make([]item, 200)
	prefix[0].ID = -1
	rows, err = items.layout.scanInto(db.Table("items").Order("id").Limit(257), prefix)
	if err != nil || len(rows) != 457 || rows[0].ID != -1 || rows[456].ID != 257 {
		t.Fatal("appended page", len(rows), err)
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

// TestRelationKeys exercises an order change after a full parameter batch and nullable named keys.
func TestRelationKeys(t *testing.T) {
	type code string
	a, b, c, empty := code("a"), code("b"), code("c"), code("")
	ref := func(k **code) *code { return *k }
	if got := relationKeys([]*code{nil, nil}, ref); got != nil {
		t.Fatal(got)
	}
	rows := []*code{nil, &a, &a, nil, &b, &c, &a, &empty, &empty, &b, nil}
	if got := relationKeys(rows, ref); !slices.Equal(got, []any{a, b, c, empty}) {
		t.Fatal(got)
	}
	ids := make([]int64, keyBatchSize+1)
	for i := range ids {
		ids[i] = int64(i)
	}
	ids = append(ids, -1, 0, -1, 1, 2)
	key := func(i *int64) *int64 { return i }
	if got, want := relationKeys(ids, key), distinctKeys(ids, key); !slices.Equal(got, want) {
		t.Fatal(got)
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
	f.Add([]byte{1, 1, 2, 2, 1, 1, 1, 3, 2, 2})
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
		scalar := make([]int64, len(ids))
		for i, id := range ids {
			scalar[i] = int64(id)
		}
		ref := func(id *int64) *int64 {
			if *id == 0 {
				return nil
			}
			return id
		}
		if got, want := relationKeys(scalar, ref), distinctKeys(scalar, ref); !slices.Equal(got, want) {
			t.Fatalf("relation keys %v, want %v", got, want)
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

// FuzzPageCapacity checks reservations without allocating a caller-sized slice.
func FuzzPageCapacity(f *testing.F) {
	for _, limit := range []int{-1, 0, 1, 127, 129, 257, 10000, math.MaxInt} {
		f.Add(limit)
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		f.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { pool.Close() })
	f.Fuzz(func(t *testing.T, limit int) {
		n, stop := pageCapacity[[300]byte](db.Limit(limit))
		if limit <= 0 {
			if n != 0 || stop != 0 {
				t.Fatal(limit, n, stop)
			}
			return
		}
		if n < 1 || n > min(limit, (16<<10)/300) {
			t.Fatal("initial", limit, n)
		}
		want := limit
		if limit > (4<<20)/300 {
			want = n
		}
		if stop != want {
			t.Fatal("ceiling", limit, n, stop)
		}
	})
}

// TestScanRowsCursorError forces a driver error after a successful scan to detect partial results.
func TestScanRowsCursorError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	scanned := 0
	query := db.Raw("SELECT 1 UNION ALL SELECT abs(-9223372036854775808)")
	result, err := scanRows(query, []int64{}, func(rows *sql.Rows, row *int64) error {
		scanned++
		return rows.Scan(row)
	})
	if err == nil || scanned != 1 || result != nil {
		t.Fatal("late cursor failure", scanned, result, err)
	}
	if pool.Stats().InUse != 0 {
		t.Fatal("cursor retained its connection")
	}
}

// TestScanRowsBlocks checks late failures and appending another cursor to a populated result.
func TestScanRowsBlocks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const sequence = "WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<4097) SELECT i FROM seq"
	scan := func(rows *sql.Rows, v *int64) error { return rows.Scan(v) }
	prefix := make([]int64, 2048)
	prefix[0] = -1
	joined, err := scanRows(db.Raw(sequence), prefix, scan)
	if err != nil || len(joined) != len(prefix)+4097 || joined[0] != -1 || joined[len(prefix)] != 1 || joined[len(joined)-1] != 4097 {
		t.Fatal(len(joined), err)
	}
	var last int64
	result, err := scanRows(db.Raw(sequence+" UNION ALL SELECT 'invalid'"), []int64{}, func(rows *sql.Rows, v *int64) error {
		if err := scan(rows, v); err != nil {
			return err
		}
		last = *v
		return nil
	})
	if err == nil || last != 4097 || result != nil || pool.Stats().InUse != 0 {
		t.Fatal(last, len(result), err)
	}
}

// TestRelatedCollation keeps Go owner keys distinct when SQL equality is case insensitive.
func TestRelatedCollation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE entries (id INTEGER PRIMARY KEY, owner TEXT COLLATE NOCASE)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO entries VALUES (1,'east'),(2,'East')").Error; err != nil {
		t.Fatal(err)
	}
	type entry struct {
		ID    int64
		Owner string
	}
	parent := Model(db, "owners", "name", func(name *string) *string { return name })
	entries := Model(db, "entries", "id", func(r *entry) *int64 { return &r.ID })
	owner := Field(entries, "owner", func(r *entry) *string { return &r.Owner })
	groups, err := Related(t.Context(), []string{"east"}, parent.Primary(), owner)
	if err != nil || len(groups["east"]) != 1 || groups["east"][0].ID != 1 || len(groups["East"]) != 1 || groups["East"][0].ID != 2 {
		t.Fatal(groups, err)
	}
}

// TestReadStatementIsolation checks that branches inherit caller settings without sharing pagination or context.
func TestReadStatementIsolation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(1)
	if err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY); INSERT INTO items VALUES (1), (2), (3), (4)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE parts (id INTEGER PRIMARY KEY, item_id INTEGER); INSERT INTO parts VALUES (1,2), (2,3), (3,4)").Error; err != nil {
		t.Fatal(err)
	}
	type item struct {
		ID    int64
		Parts int
	}
	type part struct{ ID, ItemID int64 }
	parent := db.Session(&gorm.Session{SkipHooks: true}).Unscoped().Where("id > ?", 1).Set("tenant", "a")
	items := Model(parent, "items", "id", func(r *item) *int64 { return &r.ID })
	// GORM treats a single OR term as a connector unless the predicate is grouped.
	excluded := items.Primary().Eq(1)
	excluded.expr = clause.Or(excluded.expr)
	if n, err := items.Where(excluded).Count(t.Context()); err != nil || n != 0 {
		t.Fatal("OR widened the inherited filter", n, err)
	}
	parts := Model(db, "parts", "id", func(r *part) *int64 { return &r.ID })
	key := Field(parts, "item_id", func(r *part) *int64 { return &r.ItemID })
	children := Collection(items, func(r *item, rows []part) { r.Parts = len(rows) })
	HasMany(children, key, Reference(parts, func(*part, *item) {}))
	if err := db.Callback().Row().Before("gorm:row").Register("test:scope", func(q *gorm.DB) {
		if tenant, ok := q.Get("tenant"); !ok || tenant != "a" || !q.Statement.Unscoped || !q.Statement.SkipHooks {
			t.Error("lost caller settings", q.Statement.Table)
		}
	}); err != nil {
		t.Fatal(err)
	}
	for offset := range 3 {
		t.Run(strconv.Itoa(offset), func(t *testing.T) {
			t.Parallel()
			page := items.With(children).Limit(1).Offset(offset)
			ctx := t.Context()
			_, query, err := page.rootSelect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if query.Statement.Context != ctx {
				t.Fatal("lost request context")
			}
			got, err := page.All(ctx)
			if err != nil || !slices.Equal(got, []item{{ID: int64(offset + 2), Parts: 1}}) {
				t.Fatal(got, err)
			}
			all, err := items.All(ctx)
			if err != nil || !slices.Equal(all, []item{{2, 0}, {3, 0}, {4, 0}}) {
				t.Fatal(all, err)
			}
		})
	}
}

// filterValue lets the driver observe the original backing array.
type filterValue []byte

// Value defers encoding until the query executes.
func (v filterValue) Value() (driver.Value, error) { return []byte(v), nil }

// TestFilterArgs preserves custom expressions and distinguishes NULL from empty binary values.
func TestFilterArgs(t *testing.T) {
	binary := []byte{1, 2}
	custom := filterValue{1}
	values := sql.RawBytes{1}
	args := []any{binary, []byte(nil), []byte{}, nil, custom, values}
	got := filterArgs(args)
	binary[0] = 3
	values[0] = 2
	args[3] = true
	if !slices.Equal(got[0].([]byte), []byte{1, 2}) || got[1].([]byte) != nil || got[2].([]byte) == nil {
		t.Fatal(got)
	}
	if got[3] != nil || &got[4].(filterValue)[0] != &custom[0] || got[5].(sql.RawBytes)[0] != 1 {
		t.Fatal(got)
	}
}

// TestFilterKeyCapacity checks large include and exclude sets without executing a 32K-variable SQLite query.
func TestFilterKeyCapacity(t *testing.T) {
	set := clause.IN{Values: make([]any, 32766-33)}
	for _, expr := range []clause.Expression{set, clause.Not(set)} {
		filters := []Predicate[int]{{expr: expr}, {expr: clause.Eq{Value: 1}}}
		if n := filterKeyCapacity(32766, 1, filters); n != 32 {
			t.Fatal(n)
		}
		if n := filterKeyCapacity(32766, 2, filters); n != 16 {
			t.Fatal(n)
		}
		if n := filterKeyCapacity(32766, 1, append(filters, filters...)); n != 1 {
			t.Fatal(n)
		}
	}
}
