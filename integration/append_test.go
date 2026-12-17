package integration_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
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
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE entries(source TEXT, tenant_id INTEGER, message TEXT)"); err != nil {
			t.Fatal(err)
		}
		m := orm.Model[logEntry]{Name: "entries", Columns: []string{"source", "tenant_id", "message"}, InsertColumns: []string{"source", "tenant_id", "message"},
			Bind:   func(v *logEntry, d []any) { d[0], d[1], d[2] = &v.Source, &v.Tenant, &v.Message },
			Values: func(v *logEntry, d []any) { d[0], d[1], d[2] = v.Source, v.Tenant, v.Message }}
		db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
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
		counts, err := q.GroupBy(orm.BindColumn[logEntry, *string](&m, 0)).Count(ctx)
		if err != nil || len(counts) != 1 || counts[0].Key.Source != nil || counts[0].Count != 2 {
			t.Fatal(counts, err)
		}
		if rows, err := q.OrderBy("message").All(ctx); !errors.Is(err, rejectEntry) || len(rows) != 0 {
			t.Fatal(rows, err)
		}
		if got, err := q.OrderByDesc("message").Limit(1).First(ctx); err != nil || got != entry {
			t.Fatal(got, err)
		}
	})
}

// TestAppendReports keeps duplicate rows visible in reports without exposing a writable root.
func TestAppendReports(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE events(source TEXT, message TEXT)"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO events VALUES('a','first'),('a','first'),('b','other')"); err != nil {
			t.Fatal(err)
		}
		type entry struct{ Source, Message string }
		m := orm.Model[entry]{Name: "events", Columns: []string{"source", "message"}}
		q := orm.AppendOnly(orm.Open(pool, orm.Config{Dialect: dialect}), &m).Where("source = ?", "a")
		type summary struct {
			Source string
			Total  int64
		}
		if _, err := orm.WhereSubquery(q, "source", q, "source").Delete(ctx); !errors.Is(err, orm.ErrScope) {
			t.Fatal("append-only subquery escaped its scope", err)
		}
		var r summary
		groups, err := q.Report(&r).Count(&r.Total).All(ctx)
		if err != nil || !reflect.DeepEqual(groups, []summary{{"a", 2}}) {
			t.Fatal(groups, err)
		}
		if rows, err := q.Report[entry]().All(ctx); err != nil || !reflect.DeepEqual(rows, []entry{{"a", "first"}, {"a", "first"}}) {
			t.Fatal(rows, err)
		}
		if v, err := orm.DistinctValues[string](ctx, q, "message"); err != nil || !reflect.DeepEqual(v, []string{"first"}) {
			t.Fatal(v, err)
		}
		if v, err := orm.Value[string](ctx, q, "source"); err != nil || v != "a" {
			t.Fatal(v, err)
		}
		if v, err := orm.Aggregate[string](ctx, q, "MAX", "message"); err != nil || v == nil || *v != "first" {
			t.Fatal(v, err)
		}
		if ok, err := q.Exists(ctx); err != nil || !ok {
			t.Fatal(ok, err)
		}
	})
}

// TestKeylessCleanup requires caller filters and tenant visibility even for duplicate rows.
func TestKeylessCleanup(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{"CREATE TEMPORARY TABLE snapshots(tenant_id BIGINT, device_id BIGINT)", "INSERT INTO snapshots VALUES(1,7),(1,7),(2,7),(1,8),(1,NULL)"} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			m := orm.Model[logEntry]{Name: "snapshots", Columns: []string{"tenant_id", "device_id"}}
			db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
				return []orm.Constraint{{Column: "tenant_id", Value: 1}}, nil
			}})
			q := orm.Keyless(db, &m)
			device := orm.BindColumn[logEntry, int64](&m, 1)
			for _, bad := range []orm.KeylessQuery[logEntry]{{}, q, q.Filter(orm.Condition[logEntry]{}), q.Filter(device.NotIn())} {
				if _, err := bad.Delete(ctx); err == nil {
					t.Fatal("accepted unsafe cleanup")
				}
			}
			rollback := errors.New("rollback")
			if err := db.Transaction(ctx, func(tx orm.DB) error {
				n, err := orm.Keyless(tx, &m).Filter(device.Eq(7)).Delete(ctx)
				if err != nil || n != 2 {
					t.Fatal(n, err)
				}
				return rollback
			}); !errors.Is(err, rollback) {
				t.Fatal(err)
			}
			if n, err := q.Filter(device.Eq(7), device.IsNotNull()).Delete(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := q.Count(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			var hidden int
			if err := pool.QueryRow("SELECT COUNT(*) FROM snapshots WHERE tenant_id=2").Scan(&hidden); err != nil || hidden != 1 {
				t.Fatal(hidden, err)
			}
		})
	}
}
