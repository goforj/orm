package integration_test

import (
	"context"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestRepeatedLoads checks both call orders, including two helpers extending a common path.
func TestRepeatedLoads(t *testing.T) {
	for _, d := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(d), func(t *testing.T) {
			pool := poolFor(t, d)
			for _, sql := range []string{
				"INSERT INTO monitors VALUES (1,'edge',true,'down',NULL)",
				"INSERT INTO checks VALUES (1,1,'down'),(2,1,'up')",
				"CREATE TEMPORARY TABLE notes(id BIGINT PRIMARY KEY, owner_id BIGINT,owner_kind VARCHAR(32),body VARCHAR(32))",
				"INSERT INTO notes VALUES(1,1,'check','issue'),(2,1,'monitor','production')",
			} {
				if _, err := pool.Exec(sql); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			db := orm.Open(pool, orm.Config{Dialect: d, Hooks: orm.Hooks{Before: func(context.Context, orm.DB, orm.Event) error { calls++; return nil }}})
			m := dashboard.Monitor{}
			q := m.Query(db)
			c := dashboard.Check{}.Columns()
			notes := dashboard.Check{}.WithNotes()
			nested := q.WithChecks(notes)
			plain := q.WithChecks()
			for _, query := range []dashboard.MonitorQuery{
				nested.WithChecks(), plain.WithChecks(notes), nested.WithChecks(notes),
				q.WithChecks(notes, notes), q.With(m.WithChecks(), m.WithChecks(notes)),
			} {
				calls = 0
				row, err := query.ByID(t.Context(), 1)
				if err != nil || calls != 3 || len(row.Checks) != 2 || len(row.Checks[0].Notes)+len(row.Checks[1].Notes) != 1 {
					t.Fatal(row, calls, err)
				}
			}
			calls = 0
			if row, err := plain.ByID(t.Context(), 1); err != nil || calls != 2 || len(row.Checks) != 2 || len(row.Checks[0].Notes)+len(row.Checks[1].Notes) != 0 {
				t.Fatal(row, calls, err)
			}
			down := m.WithChecks().Filter(c.Status.Eq("down"))
			calls = 0
			row, err := q.With(down, down.With(notes)).WithNotes().ByID(t.Context(), 1)
			if err != nil || calls != 4 || len(row.Checks) != 1 || len(row.Checks[0].Notes) != 1 || len(row.Notes) != 1 {
				t.Fatal(row, calls, err)
			}
			for _, condition := range []orm.Condition[dashboard.Check]{
				c.Status.Lower().Eq("down"),
				c.Status.Eq("down").Or(c.Status.Eq("failed")),
			} {
				calls = 0
				left := m.WithChecks().Filter(condition)
				right := m.WithChecks(notes).Filter(condition)
				row, err := q.With(left, right).ByID(t.Context(), 1)
				if err != nil || calls != 3 || len(row.Checks) != 1 || len(row.Checks[0].Notes) != 1 {
					t.Fatal(row, calls, err)
				}
			}
			calls = 0
			for _, bad := range []dashboard.MonitorQuery{
				q.With(m.WithChecks().Filter(c.Status.Lower().Eq("down")), m.WithChecks().Filter(c.Status.Lower().Eq("up"))),
				q.With(m.WithChecks().Filter(c.Status.Lower().Eq("down")), m.WithChecks().Filter(c.Status.Upper().Eq("down"))),
				q.With(m.WithChecks().Filter(c.ID.Eq(1).Or(c.ID.Eq(2))), m.WithChecks().Filter(c.ID.Eq(1).Or(c.ID.Eq(3)))),
				plain.With(down), q.With(down).WithChecks(), q.With(down, m.WithChecks().Filter(c.Status.Eq("up"))),
				plain.With(m.WithChecks().Sort(c.ID.Desc())), plain.With(m.WithChecks().Limit(1)),
				nested.WithChecks(notes.Limit(1)), q.WithChecks(notes, notes.Limit(1)),
			} {
				if _, err := bad.All(t.Context()); err == nil || !strings.Contains(err.Error(), "conflicting loads") || calls != 0 {
					t.Fatal(err, calls)
				}
			}
			ref := m.WithChecks()
			pending := plain.With(&ref)
			ref = down
			if _, err := pending.All(t.Context()); err == nil || calls > 1 {
				t.Fatal("reassigned path", err)
			}
		})
	}
}

// TestColumnErgonomics covers nullable text expressions, numeric deltas, and grouped conditions.
func TestColumnErgonomics(t *testing.T) {
	type reading struct {
		ID       int64
		Label    *string
		Value    float64
		Optional *float64
	}
	model := orm.Model[reading]{Name: "readings", Columns: []string{"id", "label", "value_num", "optional"}, Bind: func(r *reading, d []any) { d[0], d[1], d[2], d[3] = &r.ID, &r.Label, &r.Value, &r.Optional }}
	id := orm.BindNumberColumn[reading, int64](&model, 0)
	label := orm.BindNullableTextColumn[reading, string](&model, 1)
	value := orm.BindFloatColumn[reading, float64](&model, 2)
	optional := orm.BindNullableFloatColumn[reading, float64](&model, 3)
	for _, d := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(d), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, d)
			for _, stmt := range []string{
				"CREATE TEMPORARY TABLE readings(id BIGINT PRIMARY KEY,label VARCHAR(32),value_num DOUBLE PRECISION,optional DOUBLE PRECISION)",
				"INSERT INTO readings VALUES (1,' West ',1.5,NULL),(2,NULL,3,4),(3,'East',8,9)",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			q := model.Query(orm.Open(pool, orm.Config{Dialect: d}))
			normalized := label.Trim().Lower()
			type result struct{ Label string }
			report, err := q.Sort(id.Asc()).Report[result]().OrDefault(normalized, "Unknown").All(ctx)
			if err != nil || len(report) != 3 || report[0].Label != "west" || report[1].Label != "Unknown" || report[2].Label != "east" {
				t.Fatal(report, err)
			}
			names, err := normalized.From(q.Sort(id.Asc())).All(ctx)
			if err != nil || len(names) != 3 || names[0] == nil || *names[0] != "west" || names[1] != nil {
				t.Fatal(names, err)
			}
			for _, match := range []orm.Condition[reading]{normalized.Matches(" WEST "), normalized.Like("w%"), label.Upper().NotLike("E%"), normalized.Eq("west")} {
				row, err := q.Filter(match).First(ctx)
				if err != nil || row.ID != 1 {
					t.Fatal(row, err)
				}
			}
			choice := normalized.Like("w%").And(id.Eq(1)).Or(label.IsNull())
			change := value.Add(-0.25).And(optional.Add(0.5))
			n, err := q.Filter(choice, id.Lt(3)).Update(ctx, change)
			if err != nil || n != 2 {
				t.Fatal(n, err)
			}
			rows, err := q.Sort(id.Asc()).All(ctx)
			if err != nil || len(rows) != 3 || rows[0].Value != 1.25 || rows[0].Optional != nil || rows[1].Value != 2.75 || rows[1].Optional == nil || *rows[1].Optional != 4.5 || rows[2].Value != 8 {
				t.Fatal(rows, err)
			}
			if n, err := q.Filter(optional.In(4.5, 5.5)).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestConditionGroups prevents optional filters from widening writes or escaping policy.
func TestConditionGroups(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
			if r.Table == "monitors" {
				return []orm.Constraint{{Column: "enabled", Value: true}}, nil
			}
			return nil, nil
		}})
		if _, err := pool.Exec("INSERT INTO monitors VALUES(1,'a',true,'up',1),(2,'b',false,'down',NULL),(3,'c',true,'up',3)"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO checks VALUES(1,1,'down')"); err != nil {
			t.Fatal(err)
		}
		m := dashboard.Monitor{}.Columns()
		c := dashboard.Check{}.Columns()
		q := dashboard.Monitor{}.Query(db)
		checks := dashboard.Check{}.Query(db)
		in := m.ID.InQuery(checks, c.MonitorID)
		for _, choice := range []orm.Condition[dashboard.Monitor]{
			m.OwnerID.Eq(1).Or(m.OwnerID.IsNull()), m.ID.In().Or(in), in.Or(m.ID.Eq(2)), m.ID.Eq(2).Or(m.ID.Eq(1)).And(m.Name.Eq("a")),
		} {
			if rows, err := q.Filter(choice).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 1 {
				t.Fatal(rows, err)
			}
		}
		foreign := m.ID.InQuery(dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})), c.MonitorID)
		for _, bad := range []orm.Condition[dashboard.Monitor]{
			m.ID.NotIn().Or(m.ID.Eq(3)), m.ID.NotIn().And(m.ID.NotIn()), in.Or(foreign), foreign.And(in), m.ID.Eq(1).And(orm.Condition[dashboard.Monitor]{}),
		} {
			if n, err := q.Filter(bad).Delete(ctx); err == nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		if n, err := q.Filter(m.ID.In().Or(m.ID.In())).Delete(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

// TestReportInspect checks parameter counts, policy enforcement and validation without executing SQL.
func TestReportInspect(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	m := dashboard.Monitor{}.Columns()
	c := dashboard.Check{}.Columns()
	type summary struct {
		Name     string
		Failures int64
	}
	type counts struct {
		OwnerID *int64
		Count   int64
	}
	for _, d := range []orm.Dialect{orm.SQLite, orm.MySQL, orm.Postgres} {
		db := orm.Open(pool, orm.Config{Dialect: d, Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
			if r.Table == "monitors" {
				return []orm.Constraint{{Column: "enabled", Value: true}}, nil
			}
			return nil, nil
		}, Hooks: orm.Hooks{Before: func(context.Context, orm.DB, orm.Event) error { t.Fatal("Inspect executed SQL"); return nil }}})
		q := dashboard.Monitor{}.Query(db).Filter(m.Name.Eq("private"))
		path := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("secret"))
		report := q.Report[summary]().WithCount(path)
		groups := q.GroupBy(m.OwnerID).HavingAtLeast(2).OrderByCountDesc().Limit(3)
		custom := q.Report[counts]().GroupBy(m.OwnerID).Count().HavingAtLeast(2).OrderByCountDesc().Limit(3)
		for i, inspect := range []func(context.Context) (string, int, error){report.Inspect, groups.Inspect, custom.Inspect} {
			text, n, err := inspect(ctx)
			if err != nil || n != 3 || strings.Contains(text, "private") || strings.Contains(text, "secret") || !strings.Contains(text, "enabled") || !strings.Contains(text, "COUNT(") {
				t.Fatal(text, n, err)
			}
			if i > 0 && (!strings.Contains(text, "HAVING") || !strings.Contains(text, "ORDER BY") || !strings.Contains(text, "LIMIT 3")) {
				t.Fatal(text)
			}
			if d == orm.Postgres && !strings.Contains(text, "$3") {
				t.Fatal(text)
			}
		}
		for _, inspect := range []func(context.Context) (string, int, error){
			q.Report[summary]().Inspect, q.Report[int]().Inspect, q.WithChecks().Report[summary]().Inspect,
			q.GroupBy(m.ID, m.ID).Inspect, q.Limit(2).GroupBy(m.Name).Inspect,
			q.Report[counts]().GroupBy(m.ID).Count().Inspect, q.Report[counts]().GroupBy(m.ID).Inspect,
			q.Report[summary]().WithCount(path).Count().Inspect, q.Limit(3).Report[counts]().GroupBy(m.OwnerID).Count().Inspect,
			q.Report[summary]().WithCount(path.Limit(1)).Inspect,
		} {
			if text, n, err := inspect(ctx); err == nil || text != "" || n != 0 {
				t.Fatal(text, n, err)
			}
		}
	}
}

// TestScopeDiagnostics identifies the incompatible modifier without exposing bound values.
func TestScopeDiagnostics(t *testing.T) {
	ctx := t.Context()
	q := dashboard.Monitor{}.Query(orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite}))
	m := dashboard.Monitor{}.Columns()
	filtered := q.Filter(m.Name.Eq("private"))
	change := m.Name.Set("private")
	check := func(want string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
	for _, tc := range []struct {
		q    dashboard.MonitorQuery
		want string
	}{
		{filtered.Sort(m.ID.Desc()), "Sort"}, {filtered.Limit(1), "Limit"}, {filtered.WithChecks(), "With"},
	} {
		_, err := tc.q.Count(ctx)
		check(tc.want, err)
		_, err = tc.q.Exists(ctx)
		check(tc.want, err)
		_, err = m.ID.From(tc.q).Max(ctx)
		check(tc.want, err)
		_, err = tc.q.Update(ctx, change)
		check(tc.want, err)
	}
	_, err := q.Update(ctx, change)
	check("predicate", err)
	_, err = filtered.Update(ctx, change.And(change))
	check("name more than once", err)
	_, err = filtered.Select(m.ID).Update(ctx, dashboard.Monitor{})
	check("primary key id", err)
	_, err = filtered.Update(ctx, m.Name.Upper().Set("private"))
	check("plain mapped column", err)
	err = filtered.Insert(ctx, &dashboard.Monitor{})
	check("unfiltered", err)
}

// TestConditionPaths checks session propagation through either side of a nested child filter.
func TestConditionPaths(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	other := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	m := dashboard.Monitor{}.Columns()
	c := dashboard.Check{}.Columns()
	q := dashboard.Monitor{}.Query(db)
	foreign := dashboard.Monitor{}.Query(other)
	in := c.MonitorID.InQuery(q, m.ID)
	local := c.ID.Gt(0).And(c.Status.Eq("down"))
	for _, condition := range []orm.Condition[dashboard.Check]{local.Or(in), in.Or(local), local.And(in.Or(c.ID.Eq(0)))} {
		path := dashboard.Monitor{}.WithChecks().Filter(condition)
		if _, _, err := q.With(path).Inspect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := foreign.With(path).Inspect(t.Context()); err == nil {
			t.Fatal("accepted a child query from a different session")
		}
	}
}

// TestLoadFilterPlanning keeps policy and physical routing out of duplicate path comparisons.
func TestLoadFilterPlanning(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	calls := 0
	db := orm.Open(pool, orm.Config{
		Dialect: orm.SQLite,
		Table: func(_, table string) (string, error) {
			calls++
			return table, nil
		},
		Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
			calls++
			return nil, nil
		},
	})
	q := db.Query[dashboard.Monitor]()
	condition := dashboard.Checks().MonitorID.InQuery(q, dashboard.Monitors().ID)
	m := dashboard.Monitor{}
	query := q.With(m.WithChecks().Filter(condition), m.WithChecks().Filter(condition))
	if calls != 0 {
		t.Fatal("planning a duplicate path ran callbacks", calls)
	}
	if _, _, err := query.Inspect(t.Context()); err != nil || calls != 2 {
		t.Fatal("expected only the root policy and table resolution", err, calls)
	}
}

// TestInspectInvalidModel ensures inspection and grouped reads reject incomplete mappings consistently.
func TestInspectInvalidModel(t *testing.T) {
	ctx := t.Context()
	type row struct{ ID int64 }
	var empty orm.Query[row]
	if _, _, err := empty.Inspect(ctx); err == nil {
		t.Fatal("inspected an unmapped query")
	}
	model := orm.Model[row]{Name: "rows", Columns: []string{"id"}}
	g := model.Query(orm.DB{}).GroupBy(orm.BindNumberColumn[row, int64](&model, 0))
	_, _, inspectErr := g.Inspect(ctx)
	_, countErr := g.Count(ctx)
	if inspectErr == nil || inspectErr != countErr {
		t.Fatal(inspectErr, countErr)
	}
}

// TestCapturedFilters checks which record is updated after a caller reuses an ID variable.
func TestCapturedFilters(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'first',true,'up'),(2,'neighbor',true,'up')"); err != nil {
			t.Fatal(err)
		}
		q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		id := int64(1)
		direct := q.Where("id = ?", &id)
		set := q.WhereIn("id", []*int64{&id})
		choice := q.Where("id = ? OR id = ?", &id, 3)
		id = 2
		for _, selected := range []dashboard.MonitorQuery{set, choice, direct} {
			if r, err := selected.First(t.Context()); err != nil || r.ID != 1 {
				t.Errorf("selected %d, error %v", r.ID, err)
			}
		}
		if n, err := direct.Update(t.Context(), dashboard.Monitor{}.Columns().LastStatus.Set("down")); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		var first, neighbor string
		if err := pool.QueryRow("SELECT MAX(CASE WHEN id=1 THEN last_status END),MAX(CASE WHEN id=2 THEN last_status END) FROM monitors").Scan(&first, &neighbor); err != nil || first != "down" || neighbor != "up" {
			t.Fatalf("first %q, neighbor %q, error %v", first, neighbor, err)
		}
	})
}
