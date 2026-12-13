package orm_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// hookCounter makes struct lifecycle calls observable separately from registered callbacks.
type hookCounter struct {
	ID       int64
	Attempts int64
}

// BeforeSave models a validation step and a storage transformation.
func (c *hookCounter) BeforeSave(*gorm.DB) error {
	if c.Attempts < 0 {
		return errors.New("negative attempts")
	}
	c.Attempts *= 10
	return nil
}

// AfterFind reverses the storage transformation for native struct reads.
func (c *hookCounter) AfterFind(*gorm.DB) error {
	c.Attempts /= 10
	return nil
}

// TestModelHooks checks the stored values even when the same GORM callback observes both writes.
func TestModelHooks(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "hooks.db")) {
		t.Run(d.Name(), func(t *testing.T) {
			ctx := t.Context()
			db, name := openCounterTable(t, d)
			if err := db.Table(name).Create(&hookCounter{Attempts: -1}).Error; err == nil {
				t.Fatal("expected hook rejection")
			}
			calls := 0
			if err := db.Callback().Create().Before("gorm:create").Register("contract:create", func(tx *gorm.DB) {
				calls++
				if calls == 4 {
					tx.AddError(errors.New("callback rejection"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			native := hookCounter{Attempts: 2}
			if err := db.Table(name).Create(&native).Error; err != nil {
				t.Fatal(err)
			}
			var decoded hookCounter
			if err := db.Table(name).First(&decoded, native.ID).Error; err != nil || decoded.Attempts != 2 {
				t.Fatal(decoded, err)
			}
			table := orm.Model(db, name, "id", func(c *hookCounter) *int64 { return &c.ID })
			orm.Field(table, "attempts", func(c *hookCounter) *int64 { return &c.Attempts })
			raw, err := table.ByID(ctx, native.ID)
			if err != nil || raw.Attempts != 20 {
				t.Fatal(raw, err)
			}
			one := hookCounter{Attempts: 3}
			if err := table.Insert(ctx, &one); err != nil || one.ID == 0 {
				t.Fatal(one, err)
			}
			if err := table.InsertManyWithoutIDs(ctx, []hookCounter{{Attempts: 4}}); err != nil {
				t.Fatal(err)
			}
			if err := table.InsertDirect(ctx, []hookCounter{{Attempts: 5}}); err != nil || calls != 3 {
				t.Fatal(calls, err)
			}
			if err := table.InsertManyWithoutIDs(ctx, []hookCounter{{Attempts: 6}}); err == nil || calls != 4 {
				t.Fatal(calls, err)
			}
			rows, err := table.All(ctx)
			if err != nil || len(rows) != 4 {
				t.Fatal(rows, err)
			}
			for i, want := range []int64{20, 3, 4, 5} {
				if rows[i].Attempts != want {
					t.Fatal(rows)
				}
			}
		})
	}
}
