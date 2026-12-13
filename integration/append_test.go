package integration_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/goforj/orm"
)

type logEntry struct {
	Source  *string
	Tenant  int64
	Message string
}

var rejectEntry = errors.New("invalid entry")

// BeforeCreate normalizes the stored message without altering a previous entry.
func (e *logEntry) BeforeCreate(context.Context, orm.DB) error {
	e.Message = strings.TrimSpace(e.Message)
	return nil
}

// AfterCreate exercises rollback after a later insert has reached the driver.
func (e *logEntry) AfterCreate(context.Context, orm.DB) error {
	if e.Message == "reject" {
		return rejectEntry
	}
	return nil
}

// AfterFind rejects malformed stored data rather than returning a partial page.
func (e *logEntry) AfterFind(context.Context, orm.DB) error {
	if e.Message == "corrupt" {
		return rejectEntry
	}
	return nil
}

// TestAppendOnly checks visibility, hook rollback and the absence of keyed operations.
func TestAppendOnly(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE entries(source TEXT, tenant_id INTEGER, message TEXT)"); err != nil {
		t.Fatal(err)
	}
	m := orm.Model[logEntry]{Name: "entries", Columns: []string{"source", "tenant_id", "message"}, InsertColumns: []string{"source", "tenant_id", "message"},
		Bind:   func(v *logEntry, d []any) { d[0], d[1], d[2] = &v.Source, &v.Tenant, &v.Message },
		Values: func(v *logEntry, d []any) { d[0], d[1], d[2] = v.Source, v.Tenant, v.Message }}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
		return []orm.Constraint{{Column: "tenant_id", Value: int64(1)}}, nil
	}})
	q := orm.AppendOnly(db, &m)
	for _, method := range []string{"ByID", "WhereID", "Save", "Update", "Upsert", "Delete", "DeleteWhere", "InsertReturning", "Query"} {
		if _, ok := reflect.TypeOf(q).MethodByName(method); ok {
			t.Fatal(method)
		}
	}
	entry := logEntry{Tenant: 1, Message: " test "}
	if err := q.InsertMany(ctx, []logEntry{entry, {Tenant: 1, Message: "reject"}}); !errors.Is(err, rejectEntry) {
		t.Fatal(err)
	}
	if err := q.InsertMany(ctx, []logEntry{entry, {Tenant: 2}}); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
	if err := q.Where("message = ?", "test").Insert(ctx, &entry); err == nil {
		t.Fatal("filtered insert")
	}
	if n, err := q.Count(ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if err := q.Insert(ctx, &entry); err != nil || entry.Message != "test" {
		t.Fatal(entry, err)
	}
	if _, err := pool.Exec("INSERT INTO entries VALUES(NULL,2,'foreign'),(NULL,1,'corrupt')"); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Count(ctx); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if rows, err := q.OrderBy("message").All(ctx); !errors.Is(err, rejectEntry) || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if got, err := q.OrderByDesc("message").Limit(1).First(ctx); err != nil || got != entry {
		t.Fatal(got, err)
	}
}
