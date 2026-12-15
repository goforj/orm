package app_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	"example.com/app/internal/audit"
	"example.com/app/internal/catalog"
	"example.com/app/internal/monitoring/dashboard"
	"example.com/app/internal/reports"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// appDB limits the pool so a query escaping the caller's transaction cannot silently succeed.
func appDB(t *testing.T) (context.Context, *sql.DB, orm.DB) {
	t.Helper()
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx, pool, orm.Open(pool, orm.Config{Dialect: orm.SQLite})
}

// TestDomains checks a cross-package foreign key without an import cycle.
func TestDomains(t *testing.T) {
	ctx, _, db := appDB(t)
	a := catalog.Account{Name: "demo", TenantID: 1}
	if err := a.Query(db).Insert(ctx, &a); err != nil {
		t.Fatal(err)
	}
	accounts := db.Query[catalog.Account]()
	if err := accounts.UpdateOne(ctx, a.ID, catalog.AccountNameUpdate{}); err != nil {
		t.Fatal(err)
	}
	if n, err := accounts.UpdateEach(ctx, accounts.Edit(a.ID, catalog.AccountNameUpdate{Name: "renamed"})); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e := audit.Event{AccountID: a.ID, Title: "created"}
	if err := e.Query(db).Insert(ctx, &e); err != nil {
		t.Fatal(err)
	}
	events := db.Query[audit.Event]()
	fields := audit.Events
	if n, err := events.Filter(fields.ID.Eq(e.ID)).Update(ctx, fields.Delta.Add(0.25).And(fields.Temperature.Add(1.5))); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	fresh, err := events.Filter(fields.Description.IsNull().Or(fields.Description.Trim().Like("a%"))).First(ctx)
	if err != nil || fresh.Temperature != nil || fresh.Delta != 0.25 {
		t.Fatal(fresh, err)
	}
	pairs, err := accounts.Join(ctx, catalog.Accounts.ID, events, fields.AccountID)
	if err != nil || len(pairs) != 1 || !pairs[0].Right.Custom() || pairs[0].Left.ID != a.ID || pairs[0].Left.Name != "renamed" {
		t.Fatal(pairs, err)
	}
}

// TestNullableFields keeps SQL NULL distinct from supplied zero values in a scaffolded model.
func TestNullableFields(t *testing.T) {
	ctx, pool, base := appDB(t)
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	db := base.BindTx(tx)
	account := catalog.Account{Name: "nullable", TenantID: 3}
	if err := account.Query(db).Insert(ctx, &account); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	event := audit.Event{
		AccountID: account.ID, Title: "sample",
		Description: new(""), Attempts: new(int64(0)), Enabled: new(false),
		Temperature: new(0.0), SeenAt: &at,
	}
	events := db.Query[audit.Event]()
	if err := events.Insert(ctx, &event); err != nil {
		t.Fatal(err)
	}
	stored, err := events.ByID(ctx, event.ID)
	if err != nil || stored.Temperature == nil || *stored.Temperature != 0 || stored.SeenAt == nil || !stored.SeenAt.Equal(at) {
		t.Fatal(stored, err)
	}
	f := audit.Events
	if n, err := events.WhereID(event.ID).Select(f.Temperature, f.SeenAt).Update(ctx, audit.Event{}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	preserved, err := events.ByID(ctx, event.ID)
	if err != nil || preserved.Description == nil || *preserved.Description != "" || preserved.Attempts == nil || *preserved.Attempts != 0 || preserved.Enabled == nil || *preserved.Enabled {
		t.Fatal(preserved, err)
	}
	if err := events.UpdateOne(ctx, event.ID, f.Description.SetNull().And(f.Attempts.SetNull(), f.Enabled.SetNull())); err != nil {
		t.Fatal(err)
	}
	cleared, err := events.ByID(ctx, event.ID)
	if err != nil || cleared.Description != nil || cleared.Attempts != nil || cleared.Enabled != nil || cleared.SeenAt != nil || cleared.Temperature != nil {
		t.Fatal(cleared, err)
	}
	if err := events.UpdateOne(ctx, event.ID, f.Description.Set("").And(f.Attempts.Set(0), f.Enabled.Set(false))); err != nil {
		t.Fatal(err)
	}
	got, err := events.ByID(ctx, event.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"Description": `""`, "Attempts": "0", "Enabled": "false", "Temperature": "null", "SeenAt": "null"} {
		if string(fields[name]) != want {
			t.Errorf("%s = %s, want %s", name, fields[name], want)
		}
	}
}

// TestReport checks that sqlc sees relationships before the caller decides to commit.
func TestReport(t *testing.T) {
	ctx, pool, db := appDB(t)
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	models := db.BindTx(tx)
	a := catalog.Account{Name: "report", TenantID: 2}
	tag := catalog.Tag{ID: "red", TenantID: a.TenantID, Label: "Red"}
	if err := a.Query(models).Insert(ctx, &a); err != nil {
		t.Fatal(err)
	}
	if err := tag.Query(models).Insert(ctx, &tag); err != nil {
		t.Fatal(err)
	}
	if err := a.EditTags(models).Attach(ctx, tag.ID); err != nil {
		t.Fatal(err)
	}
	report, err := reports.New(pool).WithTx(tx).AccountSummary(ctx, reports.AccountSummaryParams{ID: a.ID, TenantID: a.TenantID})
	if err != nil || report.TagCount != 1 {
		t.Fatal(report, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if exists, err := a.Query(db).WhereID(a.ID).Exists(ctx); err != nil || exists {
		t.Fatal(exists, err)
	}
}

// TestMonitorHistory exercises generated nested loads across a page boundary.
func TestMonitorHistory(t *testing.T) {
	ctx, _, db := appDB(t)
	q := db.Query[dashboard.Monitor]()
	for _, name := range []string{"api", "web"} {
		m := dashboard.Monitor{Name: name, Enabled: true}
		if err := q.Insert(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if err := dashboard.RecordCheck(ctx, db, m.ID, "down"); err != nil {
			t.Fatal(err)
		}
		check, err := db.Query[dashboard.Check]().Filter(dashboard.Checks.MonitorID.Eq(m.ID)).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		note := dashboard.Note{OwnerID: check.ID, OwnerKind: "check", Body: name}
		if err := note.Query(db).Insert(ctx, &note); err != nil {
			t.Fatal(err)
		}
	}
	c, m := dashboard.Checks, dashboard.Monitors
	if err := q.OnConflict(m.Name).Replace(m.Enabled).Upsert(ctx, []dashboard.Monitor{{Name: "api", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
	type summary struct {
		ChecksCount int64
		ChecksMaxID *int64
		Name        string
	}
	counts, err := q.Report[summary]().Field(m.Name.Upper()).WithCount(down).WithMax(down, c.ID).All(ctx)
	if err != nil || len(counts) != 2 || counts[0].ChecksCount != 1 || counts[1].ChecksCount != 1 || counts[0].ChecksMaxID == nil || counts[1].ChecksMaxID == nil {
		t.Fatal(counts, err)
	}
	type failureSummary struct{ MonitorID, Count, MaxID int64 }
	failed := dashboard.Check{}.Query(db).Filter(c.Status.Eq("down"))
	if n, err := c.MonitorID.From(failed).CountDistinct(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if avg, err := c.ID.From(failed).Avg(ctx); err != nil || avg == nil || *avg != 1.5 {
		t.Fatal(avg, err)
	}
	pairs, err := q.Join(ctx, m.ID, failed, c.MonitorID)
	if err != nil || len(pairs) != 2 || pairs[0].Left.ID != pairs[0].Right.MonitorID {
		t.Fatal(pairs, err)
	}
	if n, err := q.Filter(m.ID.InQuery(failed, c.MonitorID)).Count(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	ranked, err := failed.Report[failureSummary]().GroupBy(c.MonitorID).
		Count().Max(c.ID).HavingAtLeast(1).OrderByCountDesc().Limit(32).All(ctx)
	if err != nil || len(ranked) != 2 || ranked[0].Count != 1 || ranked[1].MaxID == 0 {
		t.Fatal(ranked, err)
	}
	history := q.Sort(dashboard.Monitor{}.Columns().ID.Asc()).Limit(1).WithChecks(dashboard.Check{}.WithNotes())
	var last *dashboard.Monitor
	for i, name := range []string{"api", "web"} {
		page, more, err := history.PageAfter(ctx, last)
		if err != nil || len(page) != 1 || more != (i == 0) {
			t.Fatal(page, more, err)
		}
		last = &page[0]
		if last.Name != name || last.LastStatus != "down" || len(last.Checks) != 1 || len(last.Checks[0].Notes) != 1 || last.Checks[0].Notes[0].Body != name {
			t.Fatal(last)
		}
	}
}

// TestEncodedColumns checks the bytes written by both selector forms and the values read back.
func TestEncodedColumns(t *testing.T) {
	ctx, pool, db := appDB(t)
	q := db.Query[audit.Item]()
	label := audit.Label("pending")
	row := audit.Item{Label: &label, Attempts: new(audit.Count(0)), Literal: "stored-direct", Required: new(audit.Code("west"))}
	if err := q.Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	f := audit.Items
	c := row.Columns()
	// Literal is a value field. Only the pointer field should use (*Code).Value.
	if n, err := q.Filter(f.Literal.Eq(row.Literal)).Select(c.Literal).Update(ctx, row); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := q.Filter(c.Literal.Eq(row.Literal)).Update(ctx, f.Literal.Set("stored-plain")); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for _, change := range []orm.Assignment[audit.Item]{f.Code.Set("west"), c.Code.Set("west")} {
		if err := q.UpdateOne(ctx, row.ID, change.And(f.Label.Set("sent"), c.Required.Set("west"), f.Attempts.Add(1))); err != nil {
			t.Fatal(err)
		}
		var stored string
		if err := pool.QueryRowContext(ctx, "SELECT code FROM items WHERE id = ?", row.ID).Scan(&stored); err != nil || stored != "stored-west" {
			t.Fatal(stored, err)
		}
		for _, match := range []orm.Condition[audit.Item]{
			f.Label.Like("se%"), c.Label.Trim().Matches("sent"),
			f.Code.Compare(orm.EQ, c.Required), f.Required.InQuery(q, c.Code),
			c.Required.Eq("west"), f.Code.Eq("west"), c.Code.In("east", "west"), f.Code.Between("v", "x"),
			c.Code.Like("we%"), f.Code.Trim().Matches("west"),
		} {
			got, err := q.Filter(match).First(ctx)
			if err != nil || got.ID != row.ID || got.Literal != "plain" || got.Code == nil || *got.Code != "west" {
				t.Fatal(got, err)
			}
		}
		if err := q.UpdateOne(ctx, row.ID, f.Code.SetNull()); err != nil {
			t.Fatal(err)
		}
		if got, err := c.Code.From(q).First(ctx); err != nil || got != nil {
			t.Fatal(got, err)
		}
	}
	if total, err := c.Attempts.From(q).Sum(ctx); err != nil || total == nil || *total != 2 {
		t.Fatal(total, err)
	}
	if label, err := f.Label.From(q).First(ctx); err != nil || label != "sent" {
		t.Fatal(label, err)
	}
}
