package orm

import (
	"database/sql"
	"errors"
	"testing"
)

// TestUnfinishedChild prevents a caller that ignores a nested error from committing in-flight work.
func TestUnfinishedChild(t *testing.T) {
	var pending *txScope
	err := (DB{}).scoped(func(parent DB) error {
		if err := parent.scope.enter(); err != nil {
			t.Fatal(err)
		}
		err := parent.scoped(func(child DB) error {
			pending = child.scope
			return pending.enter()
		})
		if !errors.Is(err, ErrTxBusy) {
			t.Fatalf("unfinished callback returned %v", err)
		}
		parent.scope.leave()
		if err := parent.scope.enter(); !errors.Is(err, ErrTxBusy) {
			t.Fatalf("parent reopened after unfinished child: %v", err)
		}
		return nil
	})
	if !errors.Is(err, ErrTxBusy) {
		t.Fatalf("outer callback returned %v", err)
	}
	pending.leave()
	if err := pending.enter(); !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("late completion reopened expired handle: %v", err)
	}
}
