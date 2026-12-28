package integration_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestRevision checks stale edits, explicit zero, and rollback under a tenant predicate.
func TestRevision(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		q := catalog.Account{}.Query(db)
		a := catalog.Account{Name: "first", TenantID: 1}
		b := catalog.Account{Name: "second", TenantID: 1}
		if err := q.Insert(ctx, &a); err != nil {
			t.Fatal(err)
		}
		if err := q.Insert(ctx, &b); err != nil {
			t.Fatal(err)
		}
		clear := catalog.AccountNameUpdate{}
		if err := q.CompareAndSwap(ctx, a.ID, "version", 0, clear); err != nil {
			t.Fatal(err)
		}
		if err := q.CompareAndSwap(ctx, a.ID, "version", 0, clear); !errors.Is(err, orm.ErrConflict) {
			t.Fatal(err)
		}
		if _, err := q.Add(ctx, "version", 1); err == nil {
			t.Fatal("unfiltered increment")
		}
		if _, err := q.WhereID(a.ID).Add(ctx, "tenant_id", 1); err == nil {
			t.Fatal("tenant reassignment")
		}
		if n, err := q.WhereIDs([]int64{a.ID, b.ID}).Add(ctx, "version", 2); n != 2 || err != nil {
			t.Fatal(n, err)
		}
		one := q.Edit(a.ID, catalog.AccountNameUpdate{Name: "same"})
		two := q.Edit(b.ID, one.Change)
		if _, err := q.UpdateEach(ctx, one, one); err == nil {
			t.Fatal("duplicate")
		}
		if _, err := q.UpdateEach(ctx, one, two); err == nil {
			t.Fatal("collision")
		}
		got, err := q.ByID(ctx, a.ID)
		if err != nil || got.Name != "" || got.Version != 3 {
			t.Fatal(got, err)
		}
		two.Change = catalog.AccountNameUpdate{Name: "new"}
		if n, err := q.UpdateEach(ctx, one, two); n != 2 || err != nil {
			t.Fatal(n, err)
		}
		target := orm.Conflict{Columns: []string{"tenant_id", "name"}, Update: []string{"version"}}
		a.Name = "same"
		a.ID = 0
		a.Version = 9
		if err := q.Upsert(ctx, []catalog.Account{a}, target); err != nil {
			t.Fatal(err)
		}
		if v, err := q.ByID(ctx, got.ID); v.Version != 9 || err != nil {
			t.Fatal(v, err)
		}
		if err := q.DeleteRecord(ctx, &got); err != nil {
			t.Fatal(err)
		}
		a.Version++
		if err := q.Upsert(ctx, []catalog.Account{a}, target); !hiddenConflict(dialect, err) {
			t.Fatal(err)
		}
		if stored, err := q.OnlyDeleted().ByID(ctx, got.ID); err != nil || stored.Version != 9 {
			t.Fatal(stored, err)
		}
		if err := q.Save(ctx, &got); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if _, err := q.WhereID(got.ID).Restore(ctx); err != nil {
			t.Fatal(err)
		}
		got.TenantID = 2
		if err := q.Save(ctx, &got); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		if err := q.InsertManyWithoutIDs(ctx, []catalog.Account{a, {TenantID: 2, Name: "bad"}}); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	})
}

// TestCompetingIndexes requires rollback when the requested key is new but a different key exists.
func TestCompetingIndexes(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("CREATE UNIQUE INDEX status_unique ON monitors(last_status)"); err != nil {
				t.Fatal(err)
			}
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			row := dashboard.Monitor{Name: "first", LastStatus: "old"}
			if err := q.Insert(ctx, &row); err != nil {
				t.Fatal(err)
			}
			row.Enabled = true
			if err := q.Save(ctx, &row); err != nil {
				t.Fatal(err)
			}
			rows := []dashboard.Monitor{{Name: "first", LastStatus: "changed"}, {Name: "other", LastStatus: "changed"}}
			if err := q.UpsertMany(ctx, rows, "name", "last_status"); err == nil {
				t.Fatal("redirected conflict")
			}
			if got, err := q.ByID(ctx, row.ID); err != nil || got.LastStatus != "old" || !got.Enabled {
				t.Fatal(got, err)
			}
			if err := q.UpsertMany(ctx, rows[:1], "enabled", "name"); err == nil {
				t.Fatal("nonunique target")
			}
			if err := q.DeleteRecord(ctx, &row); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type tracked struct {
	ID, MonitorID int64
	Status        string
	Steps         string
}

// BeforeSave records normalization before the operation-specific hook.
func (r *tracked) BeforeSave(context.Context, orm.DB) error { r.Steps += "s"; return nil }

// AfterSave records completion of all operation-specific callbacks.
func (r *tracked) AfterSave(context.Context, orm.DB) error { r.Steps += "S"; return nil }

// BeforeCreate tags the insert in the callback trace.
func (r *tracked) BeforeCreate(context.Context, orm.DB) error { r.Steps += "c"; return nil }

// AfterCreate confirms that the insert supplied an identity.
func (r *tracked) AfterCreate(context.Context, orm.DB) error {
	if r.ID == 0 {
		return sql.ErrNoRows
	}
	r.Steps += "C"
	return nil
}

// BeforeUpdate simulates an accidental key mutation.
func (r *tracked) BeforeUpdate(context.Context, orm.DB) error {
	if r.Status == "move" {
		r.ID++
	}
	r.Steps += "u"
	return nil
}

// AfterUpdate can reject a completed statement before commit.
func (r *tracked) AfterUpdate(context.Context, orm.DB) error {
	if r.Status == "reject" {
		return orm.ErrScope
	}
	r.Steps += "U"
	return nil
}

// BeforeDelete tags the pending deletion.
func (r *tracked) BeforeDelete(context.Context, orm.DB) error { r.Steps += "d"; return nil }

// AfterDelete tags the final callback.
func (r *tracked) AfterDelete(context.Context, orm.DB) error { r.Steps += "D"; return nil }

// AfterFind checks the hydration boundary.
func (r *tracked) AfterFind(context.Context, orm.DB) error { r.Steps += "f"; return nil }

// checkedCreate can reject a generated key after the database has assigned it.
type checkedCreate struct {
	ID     int64
	Status string
}

// AfterCreate requires an assigned key and rejects the second row of a failing batch.
func (r *checkedCreate) AfterCreate(context.Context, orm.DB) error {
	if r.ID == 0 {
		return sql.ErrNoRows
	}
	if r.Status == "reject" {
		return orm.ErrScope
	}
	return nil
}

// checkedCreateQuery matches the constructor shape produced by ormgen.
type checkedCreateQuery struct {
	orm.Bound[checkedCreate, int64, checkedCreateQuery]
}

// TestPreparedCreateRollback ensures an after-hook can undo a single or batched insert.
func TestPreparedCreateRollback(t *testing.T) {
	m := orm.Model[checkedCreate]{
		Name: "checks", Columns: []string{"id", "status"},
		ID:     func(r *checkedCreate) *int64 { return &r.ID },
		Bind:   func(r *checkedCreate, d []any) { d[0], d[1] = &r.ID, &r.Status },
		Values: func(r *checkedCreate, d []any) { d[0] = r.Status },
	}
	start := m.PrepareQuery[int64, checkedCreateQuery](nil)
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		q := start(orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect}))
		one := checkedCreate{Status: "reject"}
		if err := q.Insert(ctx, &one); !errors.Is(err, orm.ErrScope) || one.ID != 0 {
			t.Fatal(one, err)
		}
		rows := []checkedCreate{{Status: "ok"}, one}
		if err := q.InsertMany(ctx, rows); !errors.Is(err, orm.ErrScope) || rows[0].ID != 0 || rows[1].ID != 0 {
			t.Fatal(rows, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if err := q.Insert(ctx, &rows[0]); err != nil || rows[0].ID == 0 {
			t.Fatal(rows, err)
		}
	})
}

// TestTypedHooks verifies callback ordering, identity checks and rollback.
func TestTypedHooks(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		m := orm.Model[tracked]{Name: "checks", Columns: []string{"id", "monitor_id", "status"}, ID: func(r *tracked) *int64 { return &r.ID }, Bind: func(r *tracked, a []any) { a[0], a[1], a[2] = &r.ID, &r.MonitorID, &r.Status }, Values: func(r *tracked, a []any) { a[0], a[1] = r.MonitorID, r.Status }}
		var calls []string
		wrap := func(s string) orm.Hooks {
			return orm.Hooks{Before: func(context.Context, orm.DB, orm.Event) error { calls = append(calls, "+"+s); return nil }, After: func(context.Context, orm.DB, orm.Event) error { calls = append(calls, "-"+s); return nil }}
		}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Chain(wrap("a"), wrap("b"))}))
		r := tracked{Status: "ok"}
		if err := q.Insert(ctx, &r); err != nil || r.Steps != "scCS" || !reflect.DeepEqual(calls, []string{"+a", "+b", "-b", "-a"}) {
			t.Fatal(err, r, calls)
		}
		if err := q.Save(ctx, &r); err != nil || r.Steps != "scCSsuUS" {
			t.Fatal(err, r)
		}
		for _, s := range []string{"move", "reject"} {
			r.Status = s
			if err := q.Save(ctx, &r); err == nil {
				t.Fatal(s)
			}
		}
		got, err := q.First(ctx)
		if err != nil || got.Steps != "f" || got.Status != "ok" {
			t.Fatal(got, err)
		}
		if err := q.DeleteRecord(ctx, &got); err != nil || got.Steps != "fdD" {
			t.Fatal(err, got)
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{Before: func(ctx context.Context, d orm.DB, _ orm.Event) error {
			return m.Query(d).Insert(ctx, &tracked{})
		}}})
		if err := m.Query(db).Insert(ctx, &tracked{}); !errors.Is(err, orm.ErrRecursion) {
			t.Fatal(err)
		}
		if n, err := q.Count(ctx); n != 0 || err != nil {
			t.Fatal(n, err)
		}
	})
}

// TestExplicitDefaults keeps omitted columns distinct from supplied zero values.
func TestExplicitDefaults(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		a := catalog.Account{TenantID: 1, Name: "default"}
		q := a.Query(db)
		for _, bad := range []string{"name", "id", "tenant_id", "missing"} {
			if err := q.InsertWithDefaults(ctx, &a, bad); err == nil {
				t.Fatal(bad)
			}
		}
		if err := q.InsertWithDefaults(ctx, &a, "version"); err != nil {
			t.Fatal(err)
		}
		if got, err := q.ByID(ctx, a.ID); err != nil || got.Version != 1 {
			t.Fatal(got, err)
		}
		a.ID = 0
		a.Name = "explicit"
		if err := q.Insert(ctx, &a); err != nil {
			t.Fatal(err)
		}
		if got, err := q.ByID(ctx, a.ID); err != nil || got.Version != 0 {
			t.Fatal(got, err)
		}
	})
}

// TestDeferredPublication keeps caller rows unchanged on a late path failure or panic.
func TestDeferredPublication(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		ctx := t.Context()
		a := catalog.Account{TenantID: 1, Name: "new"}
		q := a.Query(db)
		if err := q.Save(ctx, &a); err != nil || a.ID == 0 {
			t.Fatal(a, err)
		}
		a.Tags = []catalog.Tag{{ID: "unchanged"}}
		page := []catalog.Account{a}
		if err := q.WithTags().With(a.WithProfile().Where("oops = ?", 0)).Load(ctx, page); err == nil || len(page[0].Tags) != 1 {
			t.Fatal(page, err)
		}
		var success bool
		db = orm.Open(pool, orm.Config{Dialect: dialect, Policy: tenantPolicy, Observers: []orm.Observer{
			func(ctx context.Context, _ orm.Event) (context.Context, func(orm.Event, time.Duration, bool)) {
				return ctx, func(_ orm.Event, _ time.Duration, ok bool) { success = ok }
			},
		}, Hooks: orm.Hooks{After: func(context.Context, orm.DB, orm.Event) error { panic("test") }}}).Shard("1")
		success = true
		func() {
			defer func() {
				if recover() != "test" {
					t.Fatal("lost panic")
				}
			}()
			_, _ = a.Query(db).WhereID(a.ID).Delete(ctx)
		}()
		if success {
			t.Fatal("recorded a panicked operation as successful")
		}
		if _, err := q.ByID(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
	})
}

type encodedTenant struct{ calls int }

// Value simulates a codec which would bind a different tenant if evaluated twice.
func (v *encodedTenant) Value() (driver.Value, error) { v.calls++; return int64(v.calls), nil }

// TestCheckedBinding pins the exact driver value accepted by the policy.
func TestCheckedBinding(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		type row struct {
			ID     int64
			Tenant encodedTenant
		}
		m := orm.Model[row]{Name: "accounts", Columns: []string{"id", "tenant_id", "name", "version"}, ID: func(v *row) *int64 { return &v.ID }, Values: func(v *row, args []any) { args[0], args[1], args[2] = &v.Tenant, "encoded", 0 }}
		r := row{}
		if err := m.Query(db).Insert(ctx, &r); err != nil {
			t.Fatal(err)
		}
		if got, err := (catalog.Account{}).Query(db).ByID(ctx, r.ID); err != nil || got.TenantID != 1 || r.Tenant.calls != 1 {
			t.Fatal(got, err, r)
		}
	})
}

// TestMissingChanges rejects nil interfaces and typed nil pointers without calling their methods.
func TestMissingChanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		q := catalog.Account{}.Query(db)
		ctx := t.Context()
		a := catalog.Account{TenantID: 1, Name: "original"}
		if err := q.Insert(ctx, &a); err != nil {
			t.Fatal(err)
		}
		for _, change := range []orm.Change[catalog.Account]{nil, (*catalog.AccountNameUpdate)(nil)} {
			if _, err := q.WhereID(a.ID).Update(ctx, change); err == nil {
				t.Fatal("update")
			}
			if err := q.UpdateOne(ctx, a.ID, change); err == nil {
				t.Fatal("single")
			}
			if err := q.CompareAndSwap(ctx, a.ID, "version", 0, change); err == nil {
				t.Fatal("revision")
			}
			if n, err := q.UpdateEach(ctx, q.Edit(a.ID, catalog.AccountNameUpdate{}), q.Edit(2, change)); err == nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		if got, err := q.ByID(ctx, a.ID); err != nil || got.Name != a.Name {
			t.Fatal(got, err)
		}
	})
}

// TestWriteRouting requires one writer selection for a complete batch or pivot edit.
func TestWriteRouting(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		ctx := t.Context()
		a := catalog.Account{TenantID: 1, Name: "first"}
		if err := a.Query(db).Insert(ctx, &a); err != nil {
			t.Fatal(err)
		}
		tag := catalog.Tag{ID: "blue", TenantID: 1}
		if err := tag.Query(db).Insert(ctx, &tag); err != nil {
			t.Fatal(err)
		}
		var routes []orm.Route
		blocked := errors.New("writer unavailable")
		cfg := orm.Config{Dialect: dialect, Policy: tenantPolicy, Resolve: func(_ context.Context, r orm.Route) (*sql.DB, error) {
			routes = append(routes, r)
			if r.Shard == "2" {
				return nil, blocked
			}
			return pool, nil
		}}
		routed := orm.Open(nil, cfg).Shard("1")
		q := a.Query(routed)
		if n, err := q.UpdateEach(ctx, q.Edit(a.ID, catalog.AccountNameUpdate{Name: "updated"})); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if err := a.EditTags(routed).Attach(ctx, tag.ID); err != nil {
			t.Fatal(err)
		}
		want := orm.Route{Table: "accounts", Shard: "1", Write: true}
		if !reflect.DeepEqual(routes, []orm.Route{want, want}) {
			t.Fatal(routes)
		}
		if _, err := a.Query(routed.Shard("2")).UpdateEach(ctx, q.Edit(a.ID, catalog.AccountNameUpdate{})); !errors.Is(err, blocked) {
			t.Fatal(err)
		}
		if err := a.EditTags(routed.Shard("2")).Clear(ctx); !errors.Is(err, blocked) {
			t.Fatal(err)
		}
		got, err := a.Query(db).WithTags().ByID(ctx, a.ID)
		if err != nil || got.Name != "updated" || len(got.Tags) != 1 {
			t.Fatal(got, err)
		}
	})
}

// pendingRecord uses reference-backed fields that survive a shallow struct copy.
type pendingRecord struct {
	ID       *int64
	Payload  []byte
	Redirect bool
	Veto     bool
}

// BeforeSave changes mapped values in place so retries expose any shared storage.
func (r *pendingRecord) BeforeSave(context.Context, orm.DB) error {
	if r.Redirect {
		*r.ID = 2
	}
	r.Payload[0]++
	return nil
}

// AfterSave can reject a batch after earlier rows have already been written.
func (r *pendingRecord) AfterSave(context.Context, orm.DB) error {
	if r.Veto {
		return orm.ErrScope
	}
	return nil
}

// BeforeDelete simulates a hook accidentally targeting a different record.
func (r *pendingRecord) BeforeDelete(context.Context, orm.DB) error {
	*r.ID = 2
	return nil
}

// TestHookRetry checks the original fields and the physical rows after a rejected write.
func TestHookRetry(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		blob := "BLOB"
		if dialect == orm.Postgres {
			blob = "BYTEA"
		}
		if _, err := pool.Exec("CREATE TEMPORARY TABLE hook_retry(id BIGINT PRIMARY KEY,payload " + blob + ")"); err != nil {
			t.Fatal(err)
		}
		cols := []string{"id", "payload"}
		m := orm.Model[pendingRecord]{Name: "hook_retry", Columns: cols, InsertColumns: cols,
			Bind:   func(r *pendingRecord, d []any) { d[0], d[1] = &r.ID, &r.Payload },
			Values: func(r *pendingRecord, d []any) { d[0], d[1] = r.ID, r.Payload }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		rows := []pendingRecord{{ID: new(int64(1)), Payload: []byte("a")}, {ID: new(int64(2)), Payload: []byte("x"), Veto: true}}
		if err := q.InsertMany(ctx, rows); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		if string(rows[0].Payload) != "a" || string(rows[1].Payload) != "x" {
			t.Errorf("veto changed inputs: %v", rows)
		}
		rows[1].Veto = false
		if err := q.InsertMany(ctx, rows); err != nil {
			t.Fatal(err)
		}
		row := &rows[0]
		row.Redirect = true
		if err := q.Save(ctx, row); err == nil || *row.ID != 1 || string(row.Payload) != "b" {
			t.Errorf("failed save left key %d, payload %s, error %v", *row.ID, row.Payload, err)
		}
		row.Redirect = false
		if err := q.Save(ctx, row); err != nil {
			t.Fatal(err)
		}
		if err := q.DeleteRecord(ctx, row); err == nil || *row.ID != 1 {
			t.Errorf("failed delete left key %d, error %v", *row.ID, err)
		}
		stored, err := pool.Query("SELECT payload FROM hook_retry ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer stored.Close()
		var got []string
		for stored.Next() {
			var data []byte
			if err := stored.Scan(&data); err != nil {
				t.Fatal(err)
			}
			got = append(got, string(data))
		}
		if err := stored.Err(); err != nil || !reflect.DeepEqual(got, []string{"c", "y"}) {
			t.Fatal(got, err)
		}
	})
}
