package integration_test

import (
	"database/sql"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestInferredReport compares ranking, tie breaking and a nullable projection across SQL dialects.
func TestInferredReport(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors VALUES (1,'API',true,'down',NULL),(2,'Web',true,'down',NULL),(3,'Search',true,'down',NULL),(4,'Jobs',false,'up',7)",
				"INSERT INTO checks VALUES (1,1,'down'),(2,2,'down'),(3,3,'down'),(4,1,'down'),(5,3,'down'),(6,2,'down'),(7,3,'down'),(8,4,'down'),(9,1,'up')",
			} {
				if _, err := pool.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			c := dashboard.Check{}.Columns()
			failed := dashboard.Check{}.Query(db).Filter(c.Status.Eq("down"))

			type FailureSummary struct {
				MonitorID int64
				Count     int64
				MaxID     int64
			}
			rows, err := failed.Report[FailureSummary]().
				GroupBy(c.MonitorID).
				Count().
				Max(c.ID).
				HavingAtLeast(2).
				OrderByCountDesc().
				Limit(32).
				All(ctx)
			want := []FailureSummary{{3, 3, 7}, {1, 2, 4}, {2, 2, 6}}
			if err != nil || !reflect.DeepEqual(rows, want) {
				t.Fatal(rows, err)
			}
			t.Logf("MonitorID Count MaxID")
			for _, r := range rows {
				t.Log(r.MonitorID, r.Count, r.MaxID)
			}

			type reordered struct {
				MaxID     int64
				MonitorID int64
				Count     int64
			}
			base := failed.Report[reordered]().GroupBy(c.MonitorID).Max(c.ID).Count().OrderByCountDesc()
			if got, err := base.HavingAtLeast(2).Offset(1).First(ctx); err != nil || got != (reordered{4, 1, 2}) {
				t.Fatal(got, err)
			}
			if got, err := base.All(ctx); err != nil || len(got) != 4 || got[3] != (reordered{8, 4, 1}) {
				t.Fatal(got, err)
			}
			type stats struct {
				CountDistinctMonitorID int64
				AvgID                  float64
				MinID, MaxID, SumID    int64
			}
			info, err := failed.Report[stats]().Min(c.ID).Max(c.ID).Sum(c.ID).Avg(c.ID).CountDistinct(c.MonitorID).First(ctx)
			if err != nil || info != (stats{4, 4.5, 1, 8, 36}) {
				t.Fatal(info, err)
			}
			type nullable struct {
				Count      int64
				MaxOwnerID *int64
				MinOwnerID sql.Null[int64]
			}
			m := dashboard.Monitor{}.Columns()
			empty, err := dashboard.Monitor{}.Query(db).Filter(m.Enabled.Eq(true)).Report[nullable]().Count().Max(m.OwnerID).Min(m.OwnerID).First(ctx)
			if err != nil || empty.Count != 3 || empty.MaxOwnerID != nil || empty.MinOwnerID.Valid {
				t.Fatal(empty, err)
			}
			type custom struct {
				MonitorID, Total int64
				LastID           *int64
			}
			var r custom
			aliased, err := failed.Report(&r).GroupBy(c.MonitorID).Count(&r.Total).MaxAs(c.ID, &r.LastID).HavingAtLeast(2).OrderByCountDesc().All(ctx)
			if err != nil || len(aliased) != len(want) {
				t.Fatal(aliased, err)
			}
			for i, row := range aliased {
				if row.LastID == nil || (FailureSummary{row.MonitorID, row.Total, *row.LastID}) != want[i] {
					t.Fatal(row)
				}
			}
		})
	}
}

// TestInferredErrors rejects ambiguous projections, misspellings and invalid count clauses.
func TestInferredErrors(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	c := dashboard.Check{}.Columns()
	q := dashboard.Check{}.Query(db)
	type result struct{ MonitorID, Count, MaxID int64 }
	base := q.Report[result]().GroupBy(c.MonitorID)
	for i, bad := range []orm.Report[dashboard.Check, result]{
		base.Count().Max(c.ID).Max(c.ID),
		base.Count().Count().Max(c.ID),
		base.Count().Max(c.MonitorID),
		base.Count().Max(orm.Column[dashboard.Check, int64]{}),
		base.Count().Max(c.ID).GroupBy(c.ID),
		base.Count(new(int64), new(int64)).Max(c.ID),
		base.Count().Max(c.ID).OrderByDesc(new(int64)),
	} {
		if got, err := bad.All(ctx); err == nil || got != nil {
			t.Fatalf("case %d returned %v, error %v", i, got, err)
		}
	}
	type wrong struct{ MaxID string }
	if _, err := q.Report[wrong]().Max(c.ID).All(ctx); err == nil {
		t.Fatal("accepted integer maximum in a string")
	}
	type wrongCount struct{ Count string }
	if _, err := q.Report[wrongCount]().Count().All(ctx); err == nil {
		t.Fatal("accepted a count in a string")
	}
	type duplicate struct{ MaxID, MaxId int64 }
	if _, err := q.Report[duplicate]().Max(c.ID).All(ctx); err == nil {
		t.Fatal("accepted duplicate normalized names")
	}
	type onlyMaximum struct{ MaxID *int64 }
	maximum := q.Report[onlyMaximum]().Max(c.ID)
	if _, err := maximum.HavingAtLeast(2).All(ctx); err == nil {
		t.Fatal("accepted a count predicate without a count")
	}
	if _, err := maximum.OrderByCountDesc().All(ctx); err == nil {
		t.Fatal("accepted count ordering without a count")
	}
	if first, err := maximum.First(ctx); err != nil || first.MaxID != nil {
		t.Fatal(first, err)
	}
}

// TestInferredReads uses one result type for computed fields and two maxima from the same path.
func TestInferredReads(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors VALUES (1,' api ',true,'down',2),(2,' web ',true,'up',NULL)",
				"INSERT INTO checks VALUES (3,1,'down'),(4,1,'up'),(5,2,'up')",
			} {
				if _, err := pool.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := reportDB(t, pool, orm.Config{Dialect: dialect})
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			monitors, checks := dashboard.Monitor{}.Query(db), dashboard.Check{}.Query(db)
			down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
			type summary struct {
				ChecksMaxMonitorID *int64
				Name               string
				OwnerID            int64
				ChecksMaxID        *int64
				ChecksCount        int64
			}
			base := monitors.Sort(m.ID.Asc()).Report[summary]().
				Field(m.Name.Trim().Upper()).WithCount(down).
				WithMax(down, c.ID).WithMax(down, c.MonitorID)
			rows, err := base.OrDefault(m.OwnerID, 9).All(ctx)
			one, three := int64(1), int64(3)
			if err != nil || !reflect.DeepEqual(rows, []summary{{&one, "API", 2, &three, 1}, {Name: "WEB", OwnerID: 9}}) {
				t.Fatal(rows, err)
			}
			rows, err = base.Field(m.OwnerID.Coalesce(m.ID)).All(ctx)
			if err != nil || len(rows) != 2 || rows[1].OwnerID != 2 {
				t.Fatal(rows, err)
			}
			got, err := monitors.Filter(m.OwnerID.InQuery(checks, c.MonitorID)).All(ctx)
			if err != nil || len(got) != 1 || got[0].ID != 1 {
				t.Fatal(got, err)
			}
			right, err := checks.Filter(c.MonitorID.InQuery(monitors, m.OwnerID)).All(ctx)
			if err != nil || len(right) != 1 || right[0].ID != 5 {
				t.Fatal(right, err)
			}
			pairs, err := monitors.Join(ctx, m.OwnerID, checks, c.MonitorID)
			if err != nil || len(pairs) != 1 || pairs[0].Left.ID != 1 || pairs[0].Right.ID != 5 {
				t.Fatal(pairs, err)
			}
		})
	}
}

// TestReadBindingErrors rejects ambiguous or mismatched projections before a query can return partial data.
func TestReadBindingErrors(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
	q := dashboard.Monitor{}.Query(db)
	type label struct {
		Name    string
		OwnerID int64
	}
	var sample label
	base := q.Report(&sample)
	for i, bad := range []orm.Report[dashboard.Monitor, label]{
		base.Field(m.Name, nil), base.Field(m.Name, &sample.Name, &sample.Name),
		base.OrDefault(m.OwnerID, 0, &sample.OwnerID, &sample.OwnerID),
		base.Field(m.Name.Upper()).Field(m.Name.Lower()),
		base.Field(m.LastStatus.Lower()), base.OrDefault(m.OwnerID, 0, nil),
		q.Report((*label)(nil)).Field(m.Name),
		base.Field(orm.Column[dashboard.Monitor, string]{}),
	} {
		if rows, err := bad.All(ctx); err == nil || rows != nil {
			t.Fatal(i, rows, err)
		}
	}
	type ambiguous struct{ OwnerID, OwnerId int64 }
	if _, err := q.Report[ambiguous]().OrDefault(m.OwnerID, 1).All(ctx); err == nil {
		t.Fatal("accepted duplicate fields")
	}
	type wrong struct{ Name int64 }
	if _, err := q.Report[wrong]().Field(m.Name.Upper()).All(ctx); err == nil {
		t.Fatal("accepted a string expression in an integer")
	}
	type mixed struct{ ChecksMax, ChecksMaxID *int64 }
	if _, err := q.Report[mixed]().WithMax(dashboard.Monitor{}.WithChecks(), c.ID).All(ctx); err == nil {
		t.Fatal("accepted conflicting maximum fields")
	}
	var invalid orm.Report[dashboard.Monitor, int]
	if _, err := invalid.WithMax(dashboard.Monitor{}.WithChecks(), c.ID).All(ctx); err == nil {
		t.Fatal("accepted a scalar report")
	}
	var missing *dashboard.CheckQuery
	var empty dashboard.CheckQuery
	for _, other := range []*dashboard.CheckQuery{missing, &empty} {
		if _, err := q.Join(ctx, m.ID, other, c.MonitorID); err == nil {
			t.Fatal("accepted missing join source")
		}
		if _, err := q.InnerJoinAs[label, label](ctx, m.ID, other, c.MonitorID); err == nil {
			t.Fatal("accepted missing inner join source")
		}
		if _, err := q.LeftJoinAs[label, label](ctx, m.ID, other, c.MonitorID); err == nil {
			t.Fatal("accepted missing left join source")
		}
	}
	for i, other := range []dashboard.CheckQuery{dashboard.Check{}.Query(db.Shard("other")), dashboard.Check{}.Query(db).Limit(1), dashboard.Check{}.Query(db).WithNotes()} {
		if _, err := q.Join(ctx, m.ID, other, c.MonitorID); err == nil {
			t.Fatal("accepted invalid join", i)
		}
	}
}

// TestInferredExpressions keeps the same expression valid across scalar, grouped and related reads.
func TestInferredExpressions(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors VALUES (1,'API',true,'down',NULL),(2,'Web',true,'up',7)",
				"INSERT INTO checks VALUES (1,1,' Down '),(2,1,'down'),(3,1,'up')",
			} {
				if _, err := pool.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := reportDB(t, pool, orm.Config{Dialect: dialect})
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			monitors, checks := dashboard.Monitor{}.Query(db), dashboard.Check{}.Query(db)
			status := c.Status.Trim().Lower()
			n, err := status.From(checks).CountDistinct(ctx)
			if err != nil || n != 2 {
				t.Fatal(n, err)
			}
			type summary struct {
				MonitorID, CountDistinctStatus int64
				MinStatus                      string
			}
			row, err := checks.Report[summary]().GroupBy(c.MonitorID).
				CountDistinct(status).Min(status).First(ctx)
			if err != nil || row != (summary{1, n, "down"}) {
				t.Fatal(row, err)
			}
			type owners struct{ SumOwnerID int64 }
			total, err := monitors.Report[owners]().Sum(m.OwnerID.Coalesce(m.ID)).First(ctx)
			if err != nil || total.SumOwnerID != 8 {
				t.Fatal(total, err)
			}
			type health struct{ ChecksMinStatus *string }
			path := dashboard.Monitor{}.WithChecks()
			rows, err := monitors.Sort(m.ID.Asc()).Report[health]().WithMin(path, status).All(ctx)
			if err != nil || len(rows) != 2 || rows[0].ChecksMinStatus == nil || *rows[0].ChecksMinStatus != "down" || rows[1].ChecksMinStatus != nil {
				t.Fatal(rows, err)
			}
			var alias struct{ State string }
			got, err := checks.Report(&alias).MaxAs(status, &alias.State).First(ctx)
			if err != nil || got.State != "up" {
				t.Fatal(got, err)
			}
			if _, err := orm.ProjectWith[health](ctx, monitors, path.Min("LOWER(status)", "ChecksMinStatus")); err == nil {
				t.Fatal("accepted an expression as a legacy column name")
			}
		})
	}
}

// TestInferredExpressionBindings checks normalized field names and rejects invalid expression trees.
func TestInferredExpressionBindings(t *testing.T) {
	ctx := t.Context()
	monitors := dashboard.Monitor{}.Query(orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite}))
	m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
	type owner struct{ Owner_ID int64 }
	if _, err := monitors.Report[owner]().OrDefault(m.OwnerID, 9).All(ctx); err != nil {
		t.Fatal(err)
	}
	type stats struct{ MaxOwner_ID *int64 }
	if _, err := monitors.Report[stats]().Max(m.OwnerID).First(ctx); err != nil {
		t.Fatal(err)
	}
	var alias struct{ Label *string }
	name, status := m.Name, c.Status
	for range 9 {
		name, status = name.Trim(), status.Trim()
	}
	if _, err := monitors.Report(&alias).MaxAs(name, &alias.Label).All(ctx); err == nil {
		t.Fatal("accepted an overlong grouped expression")
	}
	if _, err := monitors.Report(&alias).WithMax(dashboard.Monitor{}.WithChecks(), status, &alias.Label).All(ctx); err == nil {
		t.Fatal("accepted an overlong child expression")
	}
}

// TestInferredAlias keeps model fields out of the choice even when they have the count's type.
func TestInferredAlias(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{
				"INSERT INTO monitors VALUES (10,'API',true,'down',NULL),(20,'Web',true,'up',NULL)",
				"INSERT INTO checks VALUES(1,10,'up'),(2,10,'down'),(3,10,'down')",
			} {
				if _, err := pool.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			page := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Sort(m.ID.Asc()).Limit(32)
			down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
			type Health struct {
				Failures int64
				Name     string
				ID       int64
			}
			rows, err := page.Report[Health]().WithCount(down).All(ctx)
			if err != nil || !reflect.DeepEqual(rows, []Health{{2, "API", 10}, {0, "Web", 20}}) {
				t.Fatal(rows, err)
			}
			type latest struct{ LastFailure *int64 }
			row, err := page.Report[latest]().WithMax(down, c.ID).First(ctx)
			if err != nil || row.LastFailure == nil || *row.LastFailure != 3 {
				t.Fatal(row, err)
			}
			type split struct{ Failures, Successes int64 }
			if _, err := page.Report[split]().WithCount(down).WithCount(dashboard.Monitor{}.WithChecks()).All(ctx); err == nil {
				t.Fatal("assigned counts by position")
			}
			type mapped struct{ ID int64 }
			if _, err := page.Report[mapped]().WithCount(down).All(ctx); err == nil {
				t.Fatal("replaced a model field")
			}
			type wrong struct{ Failures string }
			if _, err := page.Report[wrong]().WithCount(down).All(ctx); err == nil {
				t.Fatal("accepted a different result type")
			}
			type scanner struct{ Failures sql.NullString }
			if _, err := page.Report[scanner]().WithCount(down).All(ctx); err == nil {
				t.Fatal("inferred an arbitrary scanner")
			}
		})
	}
}

// TestInferredPathMembership reuses one filtered path for a page, a report and a parent predicate.
func TestInferredPathMembership(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors VALUES (1,'api',true,'down',NULL),(2,'web',true,'up',NULL),(3,'jobs',true,'up',NULL)",
				"INSERT INTO checks VALUES (1,1,'up'),(2,2,'up'),(3,2,'down'),(4,3,'up')",
			} {
				if _, err := pool.ExecContext(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := reportDB(t, pool, orm.Config{Dialect: dialect})
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			q := dashboard.Monitor{}.Query(db)
			page := q.Sort(m.ID.Asc()).Offset(1).Limit(2)
			failed := dashboard.Check{}.Query(db).Filter(c.Status.Eq("down"))
			forFailures := dashboard.Monitor{}.WithChecks().Filter(c.MonitorID.InQuery(failed, c.MonitorID))
			type result struct{ ID, ChecksCount int64 }
			rows, err := page.Report[result]().WithCount(forFailures).All(ctx)
			if err != nil || !reflect.DeepEqual(rows, []result{{2, 2}, {3, 0}}) {
				t.Fatal(rows, err)
			}
			row, err := page.With(forFailures).First(ctx)
			if err != nil || row.ID != 2 || len(row.Checks) != 2 {
				t.Fatal(row, err)
			}
			if n, err := q.WhereHas(forFailures).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}
