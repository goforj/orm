package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// errUnreadable distinguishes a rejected returned value from a failed insert.
var errUnreadable = errors.New("invalid counter representation")

// unreadable accepts writes but rejects the database representation during scanning.
type unreadable int64

// Scan simulates a codec failing after a successful insert.
func (*unreadable) Scan(any) error { return errUnreadable }

// checkReturning compares an explicit reload with the combined operation and tests rollback on scan failure.
func checkReturning(t *testing.T, d gorm.Dialector) {
	db, name := openCounterTable(t, d)
	ctx := t.Context()
	statements := 0
	count := func(*gorm.DB) { statements++ }
	if err := db.Callback().Row().After("gorm:row").Register("returning:read", count); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Create().After("gorm:create").Register("returning:create", count); err != nil {
		t.Fatal(err)
	}
	q := counters(db, name)
	input := counter{Attempts: 4}
	if err := q.Insert(ctx, &input); err != nil {
		t.Fatal(err)
	}
	if got, err := q.ByID(ctx, input.ID); err != nil || got != input || statements != 2 {
		t.Fatal("insert and read", got, statements, err)
	}
	statements = 0
	want := 1
	if d.Name() == "mysql" {
		want = 2
	}
	saved, err := q.InsertReturning(ctx, counter{Attempts: 4})
	if err != nil || saved.ID == 0 || saved.ID == input.ID || saved.Attempts != 4 || saved.Note != nil || statements != want {
		t.Fatal("returning", saved, statements, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := q.InsertReturning(canceled, counter{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}

	type badCounter struct {
		ID       int64
		Attempts unreadable
	}
	err = db.Session(&gorm.Session{DisableNestedTransaction: true}).Transaction(func(tx *gorm.DB) error {
		if _, err := counters(tx, name).InsertReturning(ctx, counter{Attempts: 5}); err != nil {
			return err
		}
		bad := orm.Model(tx, name, "id", func(c *badCounter) *int64 { return &c.ID })
		orm.Field(bad, "attempts", func(c *badCounter) *unreadable { return &c.Attempts })
		if got, err := bad.InsertReturning(ctx, badCounter{Attempts: 6}); !errors.Is(err, errUnreadable) || got != (badCounter{}) {
			t.Fatal("scan failure", got, err)
		}
		if !tx.DisableNestedTransaction {
			t.Fatal("caller configuration changed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := q.All(ctx); err != nil || len(rows) != 3 || rows[2].Attempts != 5 {
		t.Fatal("savepoint", rows, err)
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if _, err := counters(tx, name).InsertReturning(ctx, counter{Attempts: 7}); err != nil {
			return err
		}
		return gorm.ErrInvalidTransaction
	})
	if err != gorm.ErrInvalidTransaction {
		t.Fatal(err)
	}
	if n, err := q.Count(ctx); err != nil || n != 3 {
		t.Fatal("outer rollback", n, err)
	}
}
