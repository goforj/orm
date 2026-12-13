package orm

import (
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"testing"
)

// TestDirectParameterLimit rejects an over-wide row before opening a transaction.
func TestDirectParameterLimit(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	table := Model(db, "entries", "id", func(id *int64) *int64 { return id })
	table.layout.cols = make([]columnMap[int64], 32767)
	if err := table.InsertDirect(t.Context(), []int64{0}); err == nil || err.Error() != "orm: too many direct insert columns" {
		t.Fatal(err)
	}
}
