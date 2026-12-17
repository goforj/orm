package integration_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// recordCode stores a prefix that its scanner removes during hydration.
type recordCode string

// Value restores the storage prefix even if a decoded key already begins with it.
func (c *recordCode) Value() (driver.Value, error) { return "stored-" + string(*c), nil }

// Scan accepts the text representations returned by the supported drivers.
func (c *recordCode) Scan(src any) error {
	var text string
	switch v := src.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	}
	raw, ok := strings.CutPrefix(text, "stored-")
	if !ok {
		return fmt.Errorf("missing prefix for %q", text)
	}
	*c = recordCode(raw)
	return nil
}

// TestRecordRoundTrip checks that decoded values cannot redirect writes or repeat batches.
func TestRecordRoundTrip(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE coded_records(id VARCHAR(60) PRIMARY KEY, label VARCHAR(60) NOT NULL, title VARCHAR(60) NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		type record struct {
			ID, Label recordCode
			Title     string
		}
		model := orm.Model[record]{Name: "coded_records", Columns: []string{"id", "label", "title"}, InsertColumns: []string{"id", "label", "title"},
			Bind:   func(r *record, d []any) { d[0], d[1], d[2] = &r.ID, &r.Label, &r.Title },
			Values: func(r *record, d []any) { d[0], d[1], d[2] = r.ID, r.Label, r.Title }}
		q := model.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		if err := q.InsertMany(ctx, []record{{"stored-a", "stored-a", "first"}, {"stored-stored-a", "stored-b", "second"}}); err != nil {
			t.Fatal(err)
		}
		var seen []recordCode
		err := q.OrderBy("label").Batches(ctx, 1, func(batch []record) error {
			seen = append(seen, batch[0].Label)
			if len(seen) > 2 {
				return errors.New("cursor repeated a row")
			}
			return nil
		})
		if err != nil || !slices.Equal(seen, []recordCode{"a", "b"}) {
			t.Fatal(seen, err)
		}
		row, err := q.Where("title = ?", "second").First(ctx)
		if err != nil || row.ID != "stored-a" {
			t.Fatal(row, err)
		}
		row.Title = "changed"
		if err := q.Save(ctx, &row); err != nil {
			t.Fatal(err)
		}
		var label, title string
		if err := pool.QueryRow("SELECT label,title FROM coded_records WHERE id='stored-stored-a'").Scan(&label, &title); err != nil || label != "stored-b" || title != "changed" {
			t.Fatal(label, title, err)
		}
		id := orm.BindColumn[record, recordCode](&model, 0)
		labelCol := orm.BindColumn[record, recordCode](&model, 1)
		titleCol := orm.BindColumn[record, string](&model, 2)
		target := q.OnConflict(id)
		if got, err := target.FindOrCreate(ctx, row); err != nil || got != row {
			t.Fatal(got, err)
		}
		first, err := q.Filter(id.Eq("a")).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := target.InsertOrIgnore(ctx, []record{first}); err != nil {
			t.Fatal(err)
		}
		replace := target.Replace(labelCol, titleCol)
		row.Title, row.Label = "upserted", "stored-b"
		if err := replace.Upsert(ctx, []record{row}); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow("SELECT label,title FROM coded_records WHERE id='stored-stored-a'").Scan(&label, &title); err != nil || label != "stored-stored-b" || title != "upserted" {
			t.Fatal(label, title, err)
		}
		row.Title = "returned"
		if got, err := replace.UpsertReturning(ctx, row); err != nil || got != row {
			t.Fatal(got, err)
		}
		if err := q.DeleteRecord(ctx, &row); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := pool.QueryRow("SELECT COUNT(*) FROM coded_records").Scan(&count); err != nil || count != 1 {
			t.Fatal(count, err)
		}
		if err := pool.QueryRow("SELECT label,title FROM coded_records WHERE id='stored-a'").Scan(&label, &title); err != nil || label != "stored-a" || title != "first" {
			t.Fatal(label, title, err)
		}
	})
}

// TestDefaultOnlyInsert verifies readback and omission without overwriting explicit zeroes.
func TestDefaultOnlyInsert(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE preferences(id " + generatedKey(dialect) + ", priority INTEGER NOT NULL DEFAULT 7)"); err != nil {
			t.Fatal(err)
		}
		type setting struct{ ID, Priority int64 }
		m := orm.Model[setting]{Name: "preferences", Columns: []string{"id", "priority"}, Defaults: []string{"priority"},
			ID: func(r *setting) *int64 { return &r.ID }, Bind: func(r *setting, d []any) { d[0], d[1] = &r.ID, &r.Priority }, Values: func(r *setting, d []any) { d[0] = r.Priority }}
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		q := m.Query(db)
		defaults := q.Defaults(orm.BindNumberColumn[setting, int64](&m, 1))
		got, err := defaults.InsertReturning(ctx, setting{})
		if err != nil || got.ID == 0 || got.Priority != 7 {
			t.Fatal(got, err)
		}
		var second setting
		if err := defaults.Insert(ctx, &second); err != nil || second.ID == 0 || got.ID == second.ID {
			t.Fatal(second, err)
		}
		if got, err := q.InsertReturning(ctx, setting{}); err != nil || got.Priority != 0 {
			t.Fatal(got, err)
		}
		m.InsertColumns = []string{}
		m.Values = func(*setting, []any) {}
		rows := make([]setting, 2)
		if err := q.InsertMany(ctx, rows); err != nil || rows[0].ID == 0 || rows[1].ID == rows[0].ID {
			t.Fatal(rows, err)
		}
		if err := q.InsertManyWithoutIDs(ctx, make([]setting, 2)); err != nil {
			t.Fatal(err)
		}
		if n, err := q.Where("priority = ?", 7).Count(ctx); err != nil || n != 6 {
			t.Fatal(n, err)
		}
	})
}

// TestHookedContinuation keeps presentation changes out of subsequent pages.
func TestHookedContinuation(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('a',true,'a'),('b',true,'b'),('c',true,'c')"); err != nil {
			t.Fatal(err)
		}
		m := orm.Model[cursorRecord]{Name: "monitors", Columns: []string{"id", "last_status"}, Bind: func(r *cursorRecord, d []any) { d[0], d[1] = &r.ID, &r.Status }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect})).OrderBy("last_status").Limit(1)
		var last *cursorRecord
		for id := int64(1); id <= 3; id++ {
			rows, more, err := q.PageAfter(ctx, last)
			if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Status != "z" || more != (id < 3) {
				t.Fatal(rows, more, err)
			}
			last = &rows[0]
			if id < 3 {
				next, err := q.AllAfter(ctx, *last)
				if err != nil || len(next) != 1 || next[0].ID != id+1 {
					t.Fatal(next, err)
				}
			}
		}
		if _, _, err := q.Where("id < ?", 3).PageAfter(ctx, last); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	})
}

// TestDynamicFilterBranches checks that long immutable chains keep their original restrictions.
func TestDynamicFilterBranches(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		q := db.Query[dashboard.Monitor]()
		if err := q.InsertMany(ctx, []dashboard.Monitor{{Name: "first"}, {Name: "second"}}); err != nil {
			t.Fatal(err)
		}
		m := dashboard.Monitors()
		base := q.Filter(m.Name.Eq("first"))
		for i := 1; i < 32; i++ {
			base = base.Filter(m.ID.Gt(-int64(i)))
		}
		base = base.Filter(m.ID.NotIn())
		a, b := base.Where("id > ?", 0), base.Filter(m.Name.Eq("second"))
		if n, err := b.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := q.WhereAny(a, b).Update(ctx, m.Enabled.Set(true)); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if n, err := base.Count(ctx); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if n, err := a.Filter(m.ID.In()).Delete(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

// rewrittenKey simulates a hook that invalidates a public continuation.
type rewrittenKey struct {
	ID    int64
	Label string
}

// AfterFind replaces the key before the caller receives the page.
func (r *rewrittenKey) AfterFind(context.Context, orm.DB) error { r.ID++; return nil }

// TestCursorIdentityChange rejects a page whose next request would start from another record.
func TestCursorIdentityChange(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled) VALUES('a',true),('b',true)"); err != nil {
		t.Fatal(err)
	}
	m := orm.Model[rewrittenKey]{Name: "monitors", Columns: []string{"id"}, Bind: func(row *rewrittenKey, d []any) { d[0] = &row.ID }}
	q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).Limit(1)
	if rows, more, err := q.PageAfter(t.Context(), nil); err == nil || more || rows != nil {
		t.Fatal(rows, more, err)
	}
}

// scaledQuantity changes units so a raw increment would misrepresent the model.
type scaledQuantity int64

// Value stores quantities in tenths.
func (v *scaledQuantity) Value() (driver.Value, error) { return int64(*v) * 10, nil }

// TestLegacyEncodedIncrement protects existing generated number selectors until regeneration.
func TestLegacyEncodedIncrement(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled,owner_id) VALUES('a',true,30)"); err != nil {
		t.Fatal(err)
	}
	type item struct {
		ID     int64
		Amount *scaledQuantity
	}
	m := orm.Model[item]{Name: "monitors", Columns: []string{"id", "owner_id"}, Bind: func(r *item, d []any) { d[0], d[1] = &r.ID, &r.Amount }}
	q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).Where("id = ?", 1)
	amount := orm.BindNullableNumberColumn[item, scaledQuantity](&m, 1)
	if n, err := q.Update(t.Context(), amount.Add(1)); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	var raw int64
	if err := pool.QueryRow("SELECT owner_id FROM monitors").Scan(&raw); err != nil || raw != 30 {
		t.Fatal(raw, err)
	}
	if n, err := q.Update(t.Context(), amount.Set(4)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := pool.QueryRow("SELECT owner_id FROM monitors").Scan(&raw); err != nil || raw != 40 {
		t.Fatal(raw, err)
	}
}

// TestGeneratedCodecBatch verifies that decoded values and generated IDs are published together.
func TestGeneratedCodecBatch(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE coded_items(id " + generatedKey(dialect) + ", label VARCHAR(60) NOT NULL DEFAULT 'stored-default')"); err != nil {
			t.Fatal(err)
		}
		type item struct {
			ID    int64
			Label recordCode
		}
		m := orm.Model[item]{Name: "coded_items", Columns: []string{"id", "label"}, Defaults: []string{"label"},
			ID:     func(r *item) *int64 { return &r.ID },
			Bind:   func(r *item, d []any) { d[0], d[1] = &r.ID, &r.Label },
			Values: func(r *item, d []any) { d[0] = r.Label }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		rows := []item{{Label: "stored-a"}, {Label: "bad"}}
		if err := q.InsertMany(ctx, rows); err == nil || rows[0] != (item{Label: "stored-a"}) || rows[1] != (item{Label: "bad"}) {
			t.Fatal(rows, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		rows[1].Label = "stored-stored-a"
		if err := q.InsertMany(ctx, rows); err != nil || rows[0].ID == rows[1].ID {
			t.Fatal(rows, err)
		}
		for i, want := range []recordCode{"a", "stored-a"} {
			if rows[i].ID == 0 || rows[i].Label != want {
				t.Fatal(rows)
			}
			got, err := q.ByID(ctx, rows[i].ID)
			if err != nil || got != rows[i] {
				t.Fatal(got, err)
			}
		}
		var omitted item
		if err := q.InsertWithDefaults(ctx, &omitted, "label"); err != nil || omitted.Label != "" {
			t.Fatal(omitted, err)
		}
		if got, err := q.ByID(ctx, omitted.ID); err != nil || got.Label != "default" {
			t.Fatal(got, err)
		}
	})
}

// codedOwner and its child use overlapping physical and logical identities.
type codedOwner struct{ ID recordCode }

type codedOwnerQuery struct {
	orm.Bound[codedOwner, recordCode, codedOwnerQuery]
}

type codedChild struct {
	ID       int64
	Owner    recordCode
	Label    *recordCode
	Redirect bool
}

// BeforeCreate attempts a redirect to a real neighboring key.
func (c *codedChild) BeforeCreate(context.Context, orm.DB) error {
	if c.Redirect && c.Label != nil {
		*c.Label = "changed"
	} else if c.Redirect {
		c.Owner = "a"
	}
	return nil
}

// AfterCreate verifies that the logical field was never decoded twice.
func (c *codedChild) AfterCreate(context.Context, orm.DB) error {
	if c.Owner != "stored-a" {
		return errors.New("unexpected owner in hook")
	}
	return nil
}

// AfterFind redirects only the unlabelled readback to another existing owner.
func (c *codedChild) AfterFind(context.Context, orm.DB) error {
	if c.Label == nil {
		c.Owner = "a"
	}
	return nil
}

// TestEncodedRelatedWrite verifies both hook phases and a rollback against independent SQL.
func TestEncodedRelatedWrite(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		for _, stmt := range []string{"CREATE TEMPORARY TABLE coded_owners(id VARCHAR(64) PRIMARY KEY)", "INSERT INTO coded_owners VALUES('stored-a'),('stored-stored-a')", "CREATE TEMPORARY TABLE coded_children(id " + generatedKey(dialect) + ",owner_id VARCHAR(64) NOT NULL,label VARCHAR(64))"} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		owners := orm.Model[codedOwner]{Name: "coded_owners", Columns: []string{"id"}, Bind: func(r *codedOwner, d []any) { d[0] = &r.ID }}
		children := orm.Model[codedChild]{
			Name: "coded_children", Columns: []string{"id", "owner_id", "label"},
			ID:     func(r *codedChild) *int64 { return &r.ID },
			Bind:   func(r *codedChild, d []any) { d[0], d[1], d[2] = &r.ID, &r.Owner, &r.Label },
			Values: func(r *codedChild, d []any) { d[0], d[1] = r.Owner, r.Label },
		}
		q := owners.PrepareQuery[recordCode, codedOwnerQuery](nil)(db)
		path := orm.Related(&children, "owner_id", func(r *codedOwner) *recordCode { return &r.ID }, func(r *codedChild) *recordCode { return &r.Owner }, func(*codedOwner, []codedChild) {})
		for _, bad := range []codedChild{{Redirect: true}, {Owner: "a"}} {
			if _, err := orm.InsertRelated(ctx, q, "stored-a", path, bad); !errors.Is(err, orm.ErrScope) {
				t.Fatal(err)
			}
		}
		if got, err := orm.InsertRelated(ctx, q, "stored-a", path, codedChild{}); err == nil || !strings.Contains(err.Error(), "hook changed record identity") || got != (codedChild{}) {
			t.Errorf("redirected readback returned %+v, error %v", got, err)
		}
		label := orm.BindNullableColumn[codedChild, recordCode](&children, 2)
		path = path.Filter(label.Eq("initial"))
		if _, err := orm.InsertRelated(ctx, q, "stored-a", path, codedChild{Redirect: true}); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		got, err := orm.InsertRelated(ctx, q, "stored-a", path, codedChild{})
		if err != nil || got.Owner != "stored-a" || got.Label == nil {
			t.Fatal(got, err)
		}
		if *got.Label != "initial" {
			t.Fatal("retry inherited a rejected hook change", *got.Label)
		}
		var count int
		var raw string
		if err := pool.QueryRow("SELECT count(*),min(owner_id) FROM coded_children").Scan(&count, &raw); err != nil || count != 1 || raw != "stored-stored-a" {
			t.Fatal(count, raw, err)
		}
	})
}

// TestEncodedMembership crosses the visibility and insertion chunk boundaries in both directions.
func TestEncodedMembership(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		for _, stmt := range []string{"CREATE TEMPORARY TABLE endpoints(id VARCHAR(64) PRIMARY KEY)", "CREATE TEMPORARY TABLE edges(owner_id VARCHAR(64),target_id VARCHAR(64),PRIMARY KEY(owner_id,target_id))", "INSERT INTO endpoints VALUES('stored-a'),('stored-stored-a')", "INSERT INTO edges VALUES('stored-a','stored-a')"} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		type edge struct{ Owner, Target recordCode }
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		nodes := orm.Model[codedOwner]{Name: "endpoints", Columns: []string{"id"}, InsertColumns: []string{"id"}, Bind: func(r *codedOwner, d []any) { d[0] = &r.ID }, Values: func(r *codedOwner, d []any) { d[0] = r.ID }}
		cols := []string{"owner_id", "target_id"}
		edges := orm.Model[edge]{Name: "edges", Columns: cols, InsertColumns: cols, Keys: cols, Bind: func(r *edge, d []any) { d[0], d[1] = &r.Owner, &r.Target }, Values: func(r *edge, d []any) { d[0], d[1] = r.Owner, r.Target }}
		ids := make([]recordCode, 501)
		rows := make([]codedOwner, len(ids))
		for i := range ids {
			ids[i] = recordCode(fmt.Sprint(i))
			rows[i].ID = "stored-" + ids[i]
		}
		if err := nodes.Query(db).InsertManyWithoutIDs(ctx, rows); err != nil {
			t.Fatal(err)
		}
		links := orm.Membership(db, &nodes, &edges, &nodes, recordCode("stored-a"), "owner_id", "target_id", func(r *edge) recordCode { return r.Target }, func(a, b recordCode) edge { return edge{a, b} })
		if err := links.Attach(ctx, ids...); err != nil {
			t.Fatal(err)
		}
		if err := links.Replace(ctx, "missing"); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		var count int
		if err := pool.QueryRow("SELECT count(*) FROM edges WHERE owner_id='stored-stored-a'").Scan(&count); err != nil || count != 501 {
			t.Fatal(count, err)
		}
		if err := links.Clear(ctx); err != nil {
			t.Fatal(err)
		}
		var owner, target string
		if err := pool.QueryRow("SELECT count(*),min(owner_id),min(target_id) FROM edges").Scan(&count, &owner, &target); err != nil || count != 1 || owner != "stored-a" || target != "stored-a" {
			t.Fatal(count, owner, target, err)
		}
	})
}

// TestReturnedIdentity prevents a readback hook from publishing a different existing key.
func TestReturnedIdentity(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		for _, stmt := range []string{
			"CREATE TEMPORARY TABLE numbered_rows(id BIGINT PRIMARY KEY, label VARCHAR(20) NOT NULL)",
			"INSERT INTO numbered_rows VALUES(2,'neighbor')",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		cols := []string{"id", "label"}
		m := orm.Model[rewrittenKey]{Name: "numbered_rows", Columns: cols, InsertColumns: cols,
			Bind:   func(row *rewrittenKey, d []any) { d[0], d[1] = &row.ID, &row.Label },
			Values: func(row *rewrittenKey, d []any) { d[0], d[1] = row.ID, row.Label }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		target := q.OnConflict(orm.BindColumn[rewrittenKey, int64](&m, 0))
		write := target.Replace(orm.BindColumn[rewrittenKey, string](&m, 1))
		for _, op := range []string{"insert", "find", "upsert"} {
			t.Run(op, func(t *testing.T) {
				row := rewrittenKey{ID: 1, Label: op}
				var got rewrittenKey
				var err error
				switch op {
				case "insert":
					got, err = q.InsertReturning(ctx, row)
				case "find":
					got, err = target.FindOrCreate(ctx, row)
				case "upsert":
					got, err = write.UpsertReturning(ctx, row)
				}
				if err == nil || !strings.Contains(err.Error(), "hook changed record identity") || got != (rewrittenKey{}) {
					t.Errorf("hook published %+v, error %v", got, err)
				}
				var count int
				var name string
				if err := pool.QueryRow("SELECT count(*),min(label) FROM numbered_rows").Scan(&count, &name); err != nil || count != 1 || name != "neighbor" {
					t.Fatal(count, name, err)
				}
			})
		}
	})
}

// TestReadIdentity rejects changed model keys even without a continuation row.
func TestReadIdentity(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'first',true,'a'),(2,'neighbor',true,'b')"); err != nil {
			t.Fatal(err)
		}
		m := orm.Model[rewrittenKey]{Name: "monitors", Columns: []string{"id", "name"}, Bind: func(r *rewrittenKey, d []any) { d[0], d[1] = &r.ID, &r.Label }}
		m.ID = func(r *rewrittenKey) *int64 { return &r.ID }
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect})).OrderBy("id")
		if row, err := q.ByID(ctx, 1); err == nil || !strings.Contains(err.Error(), "hook changed record identity") || row != (rewrittenKey{}) {
			t.Errorf("ByID published %+v, error %v", row, err)
		}
		if rows, err := q.All(ctx); err == nil || rows != nil {
			t.Errorf("All published %+v, error %v", rows, err)
		}
		if rows, more, err := q.Limit(2).PageAfter(ctx, nil); err == nil || more || rows != nil {
			t.Errorf("final page published %+v, error %v", rows, err)
		}
		if rows, err := q.AllAfter(ctx, rewrittenKey{ID: 1}); err == nil || rows != nil {
			t.Errorf("continuation published %+v, error %v", rows, err)
		}
		called := false
		if err := q.Batches(ctx, 1, func([]rewrittenKey) error { called = true; return nil }); err == nil || called {
			t.Errorf("batch visited=%v, error %v", called, err)
		}
	})
}

// rewrittenPart models a generated ID paired with a second identity column.
type rewrittenPart struct {
	ID   int64
	Name string
}

// AfterFind changes only the caller-assigned part of the key.
func (r *rewrittenPart) AfterFind(context.Context, orm.DB) error {
	r.Name += "changed"
	return nil
}

// TestReadCompoundIdentity ensures the generated ID accessor cannot hide another key change.
func TestReadCompoundIdentity(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled) VALUES('first',true)"); err != nil {
		t.Fatal(err)
	}
	m := orm.Model[rewrittenPart]{
		Name: "monitors", Columns: []string{"id", "name"}, Keys: []string{"id", "name"},
		ID:   func(r *rewrittenPart) *int64 { return &r.ID },
		Bind: func(r *rewrittenPart, d []any) { d[0], d[1] = &r.ID, &r.Name },
	}
	rows, err := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).All(t.Context())
	if err == nil || !strings.Contains(err.Error(), "hook changed record identity") || rows != nil {
		t.Fatalf("published %+v, error %v", rows, err)
	}
}

// redirectedCheck changes its owner without changing its primary key.
type redirectedCheck struct {
	ID, MonitorID int64
}

// AfterFind simulates an accidental reassignment during presentation.
func (r *redirectedCheck) AfterFind(context.Context, orm.DB) error {
	r.MonitorID++
	return nil
}

// TestLoadIdentity keeps hooks from attaching a stored child to a neighboring parent.
func TestLoadIdentity(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled) VALUES(1,'first',true),(2,'neighbor',true)"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO checks(id,monitor_id,status) VALUES(1,1,'up')"); err != nil {
			t.Fatal(err)
		}
		type owner struct {
			ID      int64
			Checks  []redirectedCheck
			Targets []int64
		}
		m := orm.Model[owner]{Name: "monitors", Columns: []string{"id"}, Bind: func(r *owner, d []any) { d[0] = &r.ID }}
		c := orm.Model[redirectedCheck]{Name: "checks", Columns: []string{"id", "monitor_id"}, Bind: func(r *redirectedCheck, d []any) { d[0], d[1] = &r.ID, &r.MonitorID }}
		target := orm.Model[int64]{Name: "monitors", Columns: []string{"id"}, Bind: func(r *int64, d []any) { d[0] = r }}
		direct := orm.Related(&c, "monitor_id", func(r *owner) *int64 { return &r.ID }, func(r *redirectedCheck) *int64 { return &r.MonitorID }, func(r *owner, rows []redirectedCheck) { r.Checks = rows })
		through := orm.Through(&c, &target, "monitor_id", "id", "id", func(r *owner) int64 { return r.ID }, func(r *redirectedCheck) int64 { return r.MonitorID }, func(r *redirectedCheck) int64 { return r.ID }, func(r *int64) int64 { return *r }, func(r *owner, rows []int64) { r.Targets = rows })
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		for name, path := range map[string]orm.Load[owner]{"direct": direct, "keyless": direct.WithoutIdentity(), "pivot": through} {
			rows, err := q.With(path).All(t.Context())
			if err == nil || !strings.Contains(err.Error(), "hook changed record identity") || rows != nil {
				t.Errorf("%s returned %+v, error %v", name, rows, err)
			}
		}
	})
}

// TestReorderedKey keeps generated key readback independent of projection order.
func TestReorderedKey(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE reordered_keys(id " + generatedKey(dialect) + ",score BIGINT NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO reordered_keys(score) VALUES(2)"); err != nil {
			t.Fatal(err)
		}
		type row struct{ Score, ID int64 }
		m := orm.Model[row]{Name: "reordered_keys", Columns: []string{"score", "id"}, Keys: []string{"id"}, InsertColumns: []string{"score"},
			ID:     func(r *row) *int64 { return &r.ID },
			Bind:   func(r *row, d []any) { d[0], d[1] = &r.Score, &r.ID },
			Values: func(r *row, d []any) { d[0] = r.Score }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		if got, err := q.InsertReturning(ctx, row{Score: 1}); err != nil || got != (row{1, 2}) {
			t.Errorf("insert returned %+v, error %v", got, err)
		}
		if got, err := q.ByID(ctx, 1); err != nil || got != (row{2, 1}) {
			t.Errorf("lookup returned %+v, error %v", got, err)
		}
		if _, err := q.Where("absent = ?", 1).ByID(ctx, 1); err == nil {
			t.Fatal("lookup ignored invalid predicate")
		}
		inferred := m
		inferred.InsertColumns = nil
		batch := []row{{Score: 7}, {Score: 8}}
		if err := inferred.Query(orm.Open(pool, orm.Config{Dialect: dialect})).InsertMany(ctx, batch); err != nil || !slices.Equal(batch, []row{{7, 3}, {8, 4}}) {
			t.Errorf("batch returned %+v, error %v", batch, err)
		}
		compound := m
		compound.Keys = []string{"score", "id"}
		if got, err := compound.Query(orm.Open(pool, orm.Config{Dialect: dialect})).ByID(ctx, 1); err == nil {
			t.Errorf("partial key returned %+v", got)
		}
	})
}

// mixedIdentity combines a generated ID with an owner supplied by the caller.
type mixedIdentity struct {
	Owner, ID int64
	Status    string
}

// AfterCreate changes only the assigned component to exercise the complete identity check.
func (r *mixedIdentity) AfterCreate(context.Context, orm.DB) error {
	if r.Status == "move" {
		r.Owner++
	}
	return nil
}

// TestMixedIdentity checks that readback and post-create hooks use both components.
func TestMixedIdentity(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		m := orm.Model[mixedIdentity]{Name: "checks", Columns: []string{"monitor_id", "id", "status"}, Keys: []string{"monitor_id", "id"}, InsertColumns: []string{"monitor_id", "status"},
			ID:     func(r *mixedIdentity) *int64 { return &r.ID },
			Bind:   func(r *mixedIdentity, d []any) { d[0], d[1], d[2] = &r.Owner, &r.ID, &r.Status },
			Values: func(r *mixedIdentity, d []any) { d[0], d[1] = r.Owner, r.Status }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		got, err := q.InsertReturning(ctx, mixedIdentity{Owner: 9, Status: "stay"})
		if err != nil || got.Owner != 9 || got.ID == 0 || got.ID == 9 || got.Status != "stay" {
			t.Errorf("readback %+v, error %v", got, err)
		}
		bad := mixedIdentity{Owner: 12, Status: "move"}
		if err := q.Insert(ctx, &bad); err == nil || bad.ID != 0 || bad.Owner != 12 {
			t.Errorf("redirected insert %+v, error %v", bad, err)
		}
		var count, owner, id int64
		if err := pool.QueryRow("SELECT COUNT(*),MIN(monitor_id),MIN(id) FROM checks").Scan(&count, &owner, &id); err != nil || count != 1 || owner != 9 || id != got.ID {
			t.Errorf("stored %d rows, owner %d, id %d, error %v", count, owner, id, err)
		}
	})
}

// TestNullCompoundInsert checks ordinary and returning inserts on SQLite, where
// a composite primary key can otherwise include a NULL component.
func TestNullCompoundInsert(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE compound_entries(a INTEGER,b INTEGER,PRIMARY KEY(a,b))"); err != nil {
		t.Fatal(err)
	}
	type entry struct {
		A int64
		B *int64
	}
	cols := []string{"a", "b"}
	m := orm.Model[entry]{Name: "compound_entries", Columns: cols, Keys: cols, InsertColumns: cols,
		Bind:   func(r *entry, d []any) { d[0], d[1] = &r.A, &r.B },
		Values: func(r *entry, d []any) { d[0], d[1] = r.A, r.B }}
	q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	rows := []entry{{1, new(int64(10))}, {2, nil}}
	if err := q.InsertMany(ctx, rows); err == nil {
		t.Error("accepted null batch key")
	}
	if err := q.InsertManyWithoutIDs(ctx, rows[1:]); err == nil {
		t.Error("accepted null key without readback")
	}
	if _, err := q.InsertReturning(ctx, rows[1]); err == nil {
		t.Error("accepted null returning key")
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// swappedID exchanges the first two physical IDs to expose a missed conversion.
type swappedID int64

// Value is its own inverse so both stored keys have valid logical counterparts.
func (id *swappedID) Value() (driver.Value, error) {
	if *id == 1 || *id == 2 {
		return 3 - int64(*id), nil
	}
	return int64(*id), nil
}

// Scan accepts both numerical and textual integer driver values.
func (id *swappedID) Scan(src any) error {
	var n sql.NullInt64
	if err := n.Scan(src); err != nil {
		return err
	}
	*id = swappedID(n.Int64)
	if *id == 1 || *id == 2 {
		*id = 3 - *id
	}
	return nil
}

// TestGeneratedKeyCodec mirrors ormgen's integer ID accessor and named scan destination.
func TestGeneratedKeyCodec(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		type item struct {
			ID   swappedID
			Name string
		}
		m := orm.Model[item]{Name: "monitors", Columns: []string{"id", "name", "enabled"},
			ID:     func(r *item) *int64 { return (*int64)(&r.ID) },
			Bind:   func(r *item, d []any) { d[0], d[1], d[2] = &r.ID, &r.Name, new(bool) },
			Values: func(r *item, d []any) { d[0], d[1] = r.Name, true }}
		q := m.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		rows := []item{{Name: "first"}, {Name: "second"}}
		if err := q.InsertMany(ctx, rows); err != nil {
			t.Fatal(err)
		}
		if rows[0].ID != 2 || rows[1].ID != 1 {
			t.Errorf("published %+v", rows)
		}
		page, more, err := q.Limit(1).PageAfter(ctx, nil)
		if err != nil || !more || len(page) != 1 || page[0].ID != 2 {
			t.Fatal(page, more, err)
		}
		next, more, err := q.Limit(1).PageAfter(ctx, &page[0])
		if err != nil || more || len(next) != 1 || next[0].ID != 1 {
			t.Errorf("next page %+v, more %v, error %v", next, more, err)
		}
		rows[0].Name = "changed"
		if err := q.Save(ctx, &rows[0]); err != nil {
			t.Fatal(err)
		}
		var first, second string
		if err := pool.QueryRow("SELECT MAX(CASE WHEN id=1 THEN name END),MAX(CASE WHEN id=2 THEN name END) FROM monitors").Scan(&first, &second); err != nil || first != "changed" || second != "second" {
			t.Fatal(first, second, err)
		}
	})
}

// hookedGeneratedKey requires the same decoded ID at creation and on later reads.
type hookedGeneratedKey struct {
	ID   swappedID
	Name string
}

// AfterCreate rejects a physical key reaching application code.
func (r *hookedGeneratedKey) AfterCreate(context.Context, orm.DB) error {
	if r.ID != 2 {
		return fmt.Errorf("hook received %d", r.ID)
	}
	return nil
}

// TestGeneratedKeyHook keeps the physical lookup key separate from the hook's logical value.
func TestGeneratedKeyHook(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		m := orm.Model[hookedGeneratedKey]{Name: "monitors", Columns: []string{"id", "name", "enabled"},
			ID:     func(r *hookedGeneratedKey) *int64 { return (*int64)(&r.ID) },
			Bind:   func(r *hookedGeneratedKey, d []any) { d[0], d[1], d[2] = &r.ID, &r.Name, new(bool) },
			Values: func(r *hookedGeneratedKey, d []any) { d[0], d[1] = r.Name, true }}
		got, err := m.Query(orm.Open(pool, orm.Config{Dialect: dialect})).InsertReturning(t.Context(), hookedGeneratedKey{Name: "first"})
		if err != nil || got.ID != 2 || got.Name != "first" {
			t.Fatal(got, err)
		}
	})
}

// rejectedID models a codec that cannot represent every physical integer.
type rejectedID int64

// Scan accepts one key and simulates a failed scan or a zero logical ID.
func (id *rejectedID) Scan(src any) error {
	raw := src.(int64)
	if raw == 2 {
		return errors.New("rejected key")
	}
	if raw != 3 {
		*id = rejectedID(raw)
	}
	return nil
}

// Value exercises encoding errors and a different physical identity.
func (id *rejectedID) Value() (driver.Value, error) {
	switch *id {
	case 4:
		return nil, errors.New("encoding failed")
	case 5:
		return int64(6), nil
	}
	return int64(*id), nil
}

// TestGeneratedKeyRollback checks rollback before publication for both single and batch writes.
func TestGeneratedKeyRollback(t *testing.T) {
	for _, first := range []int{1, 2, 3, 4, 5} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			pool := poolFor(t, orm.SQLite)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled) VALUES(?, 'seed', true)", first-1); err != nil {
				t.Fatal(err)
			}
			type item struct {
				ID   rejectedID
				Name string
			}
			m := orm.Model[item]{Name: "monitors", Columns: []string{"id", "name", "enabled"},
				ID:     func(r *item) *int64 { return (*int64)(&r.ID) },
				Bind:   func(r *item, d []any) { d[0], d[1], d[2] = &r.ID, &r.Name, new(bool) },
				Values: func(r *item, d []any) { d[0], d[1] = r.Name, true }}
			rows := []item{{Name: "first"}}
			if first == 1 {
				rows = append(rows, item{Name: "second"})
			}
			q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
			if err := q.InsertMany(t.Context(), rows); err == nil {
				t.Fatal("accepted invalid ID")
			}
			for _, r := range rows {
				if r.ID != 0 {
					t.Fatal(rows)
				}
			}
			if first > 1 {
				if got, err := q.InsertReturning(t.Context(), rows[0]); err == nil || got != (item{}) {
					t.Errorf("invalid readback %+v, error %v", got, err)
				}
			}
			if n, err := q.Count(t.Context()); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}
