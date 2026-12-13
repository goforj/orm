package gormbridge

import (
	"database/sql"
	"errors"
	"testing"

	"gorm.io/gorm"
)

type dialect struct{ gorm.Dialector }

// Name simulates a driver without a native implementation.
func (dialect) Name() string { return "other" }

// TestInvalidSession returns existing failures before trying to borrow the underlying pool.
func TestInvalidSession(t *testing.T) {
	failed := errors.New("failed begin")
	if _, err := Borrow(&gorm.DB{Error: failed}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	session := &gorm.DB{Config: &gorm.Config{Dialector: dialect{}}, Statement: &gorm.Statement{ConnPool: &sql.DB{}}}
	if _, err := Borrow(session); err == nil {
		t.Fatal("unsupported dialect")
	}
}
