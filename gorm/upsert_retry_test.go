package orm_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// checkImportRetries injects InnoDB's victim error at a write to test retry ownership and its limit.
func checkImportRetries(t *testing.T, db *gorm.DB, table string) {
	t.Helper()
	attempts, failures := 0, 2
	name := "orm:retry_contract"
	if err := db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		attempts++
		if attempts <= failures {
			tx.AddError(&mysql.MySQLError{Number: 1213, Message: "test deadlock victim"})
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Create().Remove(name)
	record := item{Source: "retry", Name: "retry", Label: "retry"}
	conflict := orm.Conflict{Columns: []string{"source", "name"}}
	if err := items(db, table).Upsert(t.Context(), record, conflict); err != nil || attempts != 3 {
		t.Fatal(attempts, err)
	}
	failures = 8
	attempts = 0
	err := items(db, table).Upsert(t.Context(), record, conflict)
	var victim *mysql.MySQLError
	if !errors.As(err, &victim) || victim.Number != 1213 || attempts != 3 {
		t.Fatal(attempts, err)
	}
	attempts = 0
	err = db.Transaction(func(tx *gorm.DB) error { return items(tx, table).Upsert(t.Context(), record, conflict) })
	if !errors.As(err, &victim) || victim.Number != 1213 || attempts != 1 {
		t.Fatal(attempts, err)
	}
}

// checkEarlierCollision ensures a later record cannot create the missing target of an earlier conflict.
func checkEarlierCollision(t *testing.T, db *gorm.DB, table string) {
	t.Helper()
	q := items(db, table)
	rows := []item{
		{Source: "feed", Name: "missing", Label: "operator"},
		{Source: "feed", Name: "missing", Label: "free"},
	}
	calls := 0
	const callback = "orm:count_imports"
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(*gorm.DB) { calls++ }); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Create().Remove(callback)
	err := q.UpsertMany(t.Context(), rows, orm.Conflict{Columns: []string{"source", "name"}})
	if err == nil || !strings.Contains(err.Error(), "row 0") || calls != 1 {
		t.Fatal(err, calls)
	}
	if n, err := q.Where("source = ?", "feed").Count(t.Context()); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
