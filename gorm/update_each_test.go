package orm_test

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// stockKey allows different warehouses to hold the same item.
type stockKey struct{ Warehouse, Item int64 }

// stock records an independently writable quantity under a composite key.
type stock struct {
	stockKey
	Quantity int
}

// adjustment uses a reusable writer when the caller supplies concrete edits.
type adjustment struct{ Quantity int }

// ORMColumns implements the original update contract for callers using pointers and interfaces.
func (a adjustment) ORMColumns(row *stock) map[string]any {
	row.Quantity = a.Quantity
	return map[string]any{"quantity": row.Quantity}
}

// replacement deliberately overrides its embedded adjustment's column mapping.
type replacement struct {
	adjustment
	Count int
}

// ORMColumns must remain authoritative even when the embedded type has its own writer.
func (r replacement) ORMColumns(row *stock) map[string]any {
	row.Quantity = r.Count
	return map[string]any{"quantity": row.Quantity}
}

// TestBatchEncoder ensures only the exact registered value type can use temporary map storage.
func TestBatchEncoder(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE stock (warehouse INTEGER, item INTEGER, quantity INTEGER, PRIMARY KEY(warehouse,item))").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO stock VALUES(1,1,0),(2,1,0)").Error; err != nil {
		t.Fatal(err)
	}
	table := orm.CompositeModel(db, "stock", func(s *stock) stockKey { return s.stockKey }, func(k stockKey) []any { return []any{k.Warehouse, k.Item} }, "warehouse", "item")
	orm.Field(table, "quantity", func(s *stock) *int { return &s.Quantity })
	calls := 0
	orm.MapUpdateInto(table, func(a adjustment, row *stock, values map[string]any) {
		if len(values) != 0 {
			t.Fatal("retained previous edit", values)
		}
		calls++
		row.Quantity = a.Quantity
		values["quantity"] = row.Quantity
	})
	orm.MapUpdate[replacement](table)
	ctx := t.Context()
	a, b := stockKey{1, 1}, stockKey{2, 1}
	check := func(wantA, wantB int) {
		t.Helper()
		var got []int
		if err := db.Raw("SELECT quantity FROM stock ORDER BY warehouse").Scan(&got).Error; err != nil || len(got) != 2 || got[0] != wantA || got[1] != wantB {
			t.Fatal(got, err)
		}
	}
	if n, err := orm.UpdateEach(ctx, table, map[stockKey]adjustment{a: {1}, b: {2}}); err != nil || n != 2 || calls != 2 {
		t.Fatal(n, err, calls)
	}
	check(1, 2)
	if _, err := orm.UpdateEach(ctx, table, map[stockKey]replacement{b: {Count: 3}}); err != nil {
		t.Fatal(err)
	}
	check(1, 3)
	if _, err := orm.UpdateEach(ctx, table, map[stockKey]*adjustment{a: {4}}); err != nil {
		t.Fatal(err)
	}
	check(4, 3)
	if _, err := orm.UpdateEach(ctx, table, map[stockKey]orm.Changes[stock]{a: replacement{Count: 5}, b: adjustment{6}}); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	check(5, 6)
	if _, err := orm.UpdateEach(ctx, table, map[stockKey]orm.Changes[stock]{a: nil}); err == nil {
		t.Fatal("accepted nil update")
	}
	if _, err := orm.UpdateEach(ctx, table, map[stockKey]*adjustment{a: nil}); err == nil {
		t.Fatal("accepted typed nil update")
	}
	check(5, 6)
}

// TestBatchEncoderColumns rejects unsafe mappings before the driver sees a statement.
func TestBatchEncoderColumns(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, column := range []string{"", "id", "unknown"} {
		table := orm.Model(db, "stock", "id", func(s *stock) *int64 { return &s.Item })
		orm.MapUpdateInto(table, func(a adjustment, _ *stock, dst map[string]any) {
			if column != "" {
				dst[column] = a.Quantity
			}
		})
		_, err := orm.UpdateEach(t.Context(), table, map[int64]adjustment{1: {1}})
		want := "orm: update requires a column"
		if column != "" {
			want = "orm: invalid update column \"" + column + "\""
		}
		if err == nil || err.Error() != want {
			t.Fatal(column, err)
		}
	}
}
