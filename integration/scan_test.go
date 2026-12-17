package integration_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// reportDB gives correlated report expressions a reusable copy of the seeded checks.
func reportDB(t *testing.T, pool *sql.DB, cfg orm.Config) orm.DB {
	t.Helper()
	if cfg.Dialect == orm.MySQL {
		cfg.Table = mysqlSnapshots(t, pool, "checks")
	}
	return orm.Open(pool, cfg)
}

// mysqlSnapshots isolates read fixtures that reference a table twice in one statement.
// MySQL cannot reopen a temporary table within the same statement.
func mysqlSnapshots(t *testing.T, pool *sql.DB, names ...string) func(string, string) (string, error) {
	t.Helper()
	tables := make(map[string]string, len(names))
	for _, name := range names {
		table := "snapshot_" + name + "_" + strings.ToLower(rand.Text())
		if _, err := pool.Exec("CREATE TABLE " + table + " AS SELECT * FROM " + name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
		tables[name] = table
	}
	return func(_, name string) (string, error) {
		if table, ok := tables[name]; ok {
			return table, nil
		}
		return name, nil
	}
}

// TestScanReport checks filtered aggregates, nullable results, and independent branches.
func TestScanReport(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'first',true,'up'),(2,'second',true,'down')",
				"INSERT INTO checks(id,monitor_id,status) VALUES(1,1,'down'),(2,1,'up'),(3,1,'down')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			var reads int
			db := reportDB(t, pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error {
				reads++
				if e.Rows != 2 || e.Operation != "select" {
					t.Fatal(e)
				}
				return nil
			}}})
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			q := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc())
			down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
			type summary struct {
				ChecksSum, ChecksMin, ChecksMax *int64
				ChecksAvg                       *float64
				Name                            string
				ChecksCount                     int64
				ChecksExists                    bool
			}
			base := q.Report[summary]().WithCount(down).WithExists(down)
			rows, err := base.WithSum(down, c.ID).WithMin(down, c.ID).WithMax(down, c.ID).WithAvg(down, c.ID).All(ctx)
			one, three, four, mean := int64(1), int64(3), int64(4), float64(2)
			want := []summary{{&four, &one, &three, &mean, "first", 2, true}, {Name: "second"}}
			if err != nil || reads != 1 || !reflect.DeepEqual(rows, want) {
				t.Fatal(rows, reads, err)
			}
			type label struct {
				Title       string
				ChecksCount int64
			}
			var sampleLabel label
			labels, err := q.Report(&sampleLabel).WithCount(down).Field(m.Name.Upper(), &sampleLabel.Title).All(ctx)
			if err != nil || !reflect.DeepEqual(labels, []label{{"FIRST", 2}, {"SECOND", 0}}) {
				t.Fatal(labels, err)
			}
			type counts struct {
				ChecksExists bool
				ChecksCount  int64
			}
			if short, err := q.Report[counts]().WithCount(down).WithExists(down).All(ctx); err != nil || !reflect.DeepEqual(short, []counts{{true, 2}, {}}) {
				t.Fatal(short, err)
			}
			type result struct {
				HasFailures bool
				Last        *int64
			}
			var sample result
			aliases, err := q.Report(&sample).WithExists(down, &sample.HasFailures).WithMax(down, c.ID, &sample.Last).All(ctx)
			if err != nil || !reflect.DeepEqual(aliases, []result{{true, &three}, {}}) || sample != (result{}) {
				t.Fatal(aliases, err, sample)
			}
		})
	}
}

// TestScanErrors ensures invalid bindings fail before execution.
func TestScanErrors(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
	q := dashboard.Monitor{}.Query(db)
	path := dashboard.Monitor{}.WithChecks()
	type row struct {
		Name  string
		Total int64
	}
	var r, other row
	base := q.Report(&r)
	count := base.Count(&r.Total)
	for i, report := range []orm.Report[dashboard.Monitor, row]{
		{}, q.Report(&r, &other), q.Report((*row)(nil)),
		base.WithCount(path, &other.Total), base.WithCount(path, nil), base.WithCount(path, &r.Total, &r.Total),
		base.WithCount(orm.Path[dashboard.Monitor, dashboard.Check]{}, &r.Total),
		base.WithCount(path, &r.Total).WithCount(path, &r.Total), base.WithCount(path.Named("")),
		base.WithSum[dashboard.Check, int64](path, nil), base.WithAvg(path, orm.Column[dashboard.Check, int64]{}),
		base.WithMax(path, (*orm.Column[dashboard.Check, int64])(nil)), base.WithMax(path, c.ID, new(*int64)),
		count.GroupBy(nil), count.GroupBy(m.ID), count.GroupBy(m.Name, m.ID), count.GroupBy(m.Name, m.Name),
		count.GroupBy(m.Name).GroupBy(m.Name), base.GroupBy(m.Name), count.WithCount(path),
		q.WithChecks().Report(&r).WithCount(path, &r.Total), q.Limit(1).Report(&r).Count(&r.Total),
		q.Limit(-1).Report(&r).WithCount(path, &r.Total), base.WithCount(path.Limit(1), &r.Total),
	} {
		if rows, err := report.All(ctx); err == nil || rows != nil {
			t.Fatalf("case %d got %v %v", i, rows, err)
		}
	}
}

// vetoRow rejects the second result after the first has already been scanned.
type vetoRow struct{ ID int64 }

var errVeto = errors.New("reject result")

// AfterFind exercises hook failure before a scan publishes its slice.
func (r *vetoRow) AfterFind(context.Context, orm.DB) error {
	if r.ID == 2 {
		return errVeto
	}
	return nil
}

// TestScanAtomic verifies that late conversion and hook failures discard all results.
func TestScanAtomic(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'1',true,'up'),(2,'bad',true,'down')"); err != nil {
			t.Fatal(err)
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		m := dashboard.Monitor{}.Columns()
		q := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc())
		type row struct{ Name int }
		if rows, err := q.Report[row]().All(ctx); err == nil || rows != nil {
			t.Fatal(rows, err)
		}
		if rows, err := q.Report[vetoRow]().All(ctx); !errors.Is(err, errVeto) || rows != nil {
			t.Fatal(rows, err)
		}
		if first, err := q.Report[row]().First(ctx); err != nil || first.Name != 1 {
			t.Fatal(first, err)
		}
		if rows, err := q.Limit(0).Report[row]().All(ctx); err != nil || rows == nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
		if _, err := q.Limit(0).Report[row]().First(ctx); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	})
}

// TestReportBinding checks inferred types before the driver can coerce numbers into text.
func TestReportBinding(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'API',true,'up')"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO checks(id,monitor_id,status) VALUES(3,1,'down')"); err != nil {
			t.Fatal(err)
		}
		q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
		path := dashboard.Monitor{}.WithChecks()
		type bad struct{ ChecksMax string }
		if rows, err := q.Report[bad]().WithMax(path, c.ID).All(ctx); err == nil || rows != nil {
			t.Fatal(rows, err)
		}
		type scanned struct{ ChecksMax sql.NullInt64 }
		if got, err := q.Report[scanned]().WithMax(path, c.ID).First(ctx); err != nil || !got.ChecksMax.Valid || got.ChecksMax.Int64 != 3 {
			t.Fatal(got, err)
		}
		var r struct {
			Name    string
			OwnerID int64
		}
		base := q.Report(&r)
		row, err := base.Field(m.Name.Lower(), &r.Name).OrDefault(m.OwnerID, 42, &r.OwnerID).First(ctx)
		if err != nil || row.Name != "api" || row.OwnerID != 42 {
			t.Fatal(row, err)
		}
		if _, err := base.Field(m.Name, &r.Name).Field(m.Name.Lower(), &r.Name).All(ctx); err == nil {
			t.Fatal("accepted duplicate target")
		}
		if _, err := base.Field[string](nil, &r.Name).All(ctx); err == nil {
			t.Fatal("accepted missing expression")
		}
		if _, err := base.OrDefault[int64](nil, 0, &r.OwnerID).All(ctx); err == nil {
			t.Fatal("accepted missing fallback column")
		}
		if _, err := q.Report[struct{}]().First(ctx); err == nil || errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		var maxID struct{ Last int64 }
		if got, err := q.Report(&maxID).MaxAs(m.ID, &maxID.Last).First(ctx); err != nil || got.Last != 1 {
			t.Fatal(got, err)
		}
		if _, err := q.Report[bad]().Count(new(int64)).All(ctx); err == nil {
			t.Fatal("missing sample")
		}
	})
}

// TestDistinctGroups keeps explicit grouping separate from ordinary projection and count filters.
func TestDistinctGroups(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors VALUES (1,'a',true,'ok',8),(2,'b',true,'ok',8),(3,'c',true,'ok',NULL),(4,'d',false,'ok',7)"); err != nil {
			t.Fatal(err)
		}
		m := dashboard.Monitor{}.Columns()
		q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Filter(m.Enabled.Eq(true))
		type owner struct{ OwnerID *int64 }
		var key owner
		rows := q.Report(&key)
		distinct := rows.GroupBy(m.OwnerID)
		stmt, args, err := distinct.Inspect(ctx)
		group := `GROUP BY "owner_id"`
		if dialect == orm.MySQL {
			group = "GROUP BY `owner_id`"
		}
		if err != nil || args != 1 || strings.Contains(stmt, "COUNT(") || !strings.Contains(stmt, group) {
			t.Fatal(stmt, args, err)
		}
		first, err := distinct.OrderByDesc(&key.OwnerID).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// PostgreSQL sorts NULL first for DESC. The other engines put it last.
		if dialect == orm.Postgres {
			if first.OwnerID != nil {
				t.Fatal(first)
			}
		} else if first.OwnerID == nil || *first.OwnerID != 8 {
			t.Fatal(first, err)
		}
		if all, err := distinct.All(ctx); err != nil || len(all) != 2 {
			t.Fatal(all, err)
		}
		if all, err := rows.All(ctx); err != nil || len(all) != 3 {
			t.Fatal(all, err)
		}
		for _, invalid := range []orm.Report[dashboard.Monitor, owner]{
			rows.GroupBy(nil), rows.GroupBy(m.Name), rows.GroupBy(m.OwnerID, m.ID),
			rows.OrderBy(&key.OwnerID), rows.HavingAtLeast(2), distinct.HavingAtLeast(2),
			distinct.OrderByCountDesc(), distinct.Having(&key.OwnerID, orm.EQ, new(int64)),
		} {
			if _, _, err := invalid.Inspect(ctx); err == nil {
				t.Fatal("accepted invalid grouped query")
			}
		}
	})
}

// TestScanIgnoredFields keeps presentation state out of projections even when its name matches a column.
func TestScanIgnoredFields(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'first',true,'up'),(2,'second',true,'down')",
				"INSERT INTO checks(id,monitor_id,status) VALUES(1,1,'down')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := reportDB(t, pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			checks := dashboard.Check{}.Query(db)
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			type card struct {
				Name string
				ID   int64  `db:"-"`
				URL  string `db:"-"`
			}
			view := q.Sort(m.ID.Asc()).Report[card]()
			stmt, _, err := view.Inspect(ctx)
			if err != nil || strings.Contains(strings.Split(strings.ToLower(stmt), " from ")[0], "id") {
				t.Fatal(stmt, err)
			}
			rows, err := view.All(ctx)
			if err != nil || !slices.Equal(rows, []card{{Name: "first"}, {Name: "second"}}) {
				t.Fatal(rows, err)
			}
			type state struct {
				ID     *int64
				Status string `db:"-"`
			}
			pairs, err := q.InnerJoinAs[card, state](ctx, m.ID, checks, c.MonitorID)
			if err != nil || len(pairs) != 1 || pairs[0].Left != rows[0] || pairs[0].Right.ID == nil || *pairs[0].Right.ID != 1 || pairs[0].Right.Status != "" {
				t.Fatal(pairs, err)
			}
			all, err := q.LeftJoinAs[card, state](ctx, m.ID, checks, c.MonitorID)
			if err != nil || len(all) != 2 {
				t.Fatal(all, err)
			}
			for _, pair := range all {
				if (pair.Right.ID == nil) != (pair.Left.Name == "second") || pair.Right.Status != "" {
					t.Fatal(pair)
				}
			}
			type total struct {
				ChecksCount string `db:"-"`
				Visits      int64
			}
			path := dashboard.Monitor{}.WithChecks()
			count, err := q.Filter(m.ID.Eq(1)).Report[total]().WithCount(path).First(ctx)
			if err != nil || count != (total{Visits: 1}) {
				t.Fatal(count, err)
			}
			type ignored struct {
				ID int64 `db:"-"`
			}
			var x ignored
			for _, bad := range []orm.Report[dashboard.Monitor, ignored]{
				q.Report(&x), q.Report(&x).Field(m.ID), q.Report(&x).Field(m.ID, &x.ID), q.Report(&x).WithCount(path, &x.ID),
			} {
				if _, _, err := bad.Inspect(ctx); err == nil {
					t.Fatal("inspected an ignored destination")
				}
				if _, err := bad.All(ctx); err == nil {
					t.Fatal("read an ignored destination")
				}
			}
			// The original package functions selected every exported field regardless of tags.
			legacy, err := orm.ProjectWith[ignored](ctx, q.Filter(m.ID.Eq(1)))
			if err != nil || !slices.Equal(legacy, []ignored{{ID: 1}}) {
				t.Fatal(legacy, err)
			}
			joined, err := orm.JoinAs[ignored, ignored](ctx, q, "id", checks, "monitor_id")
			if err != nil || len(joined) != 1 || joined[0].Left.ID != 1 || joined[0].Right.ID != 1 {
				t.Fatal(joined, err)
			}
		})
	}
}

// TestProjectionBindings rejects an incomplete second binding before it can overwrite the first row.
func TestProjectionBindings(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled) VALUES('first',true),('second',true)"); err != nil {
		t.Fatal(err)
	}
	q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).OrderBy("id").Limit(2)
	var first *string
	rows, err := orm.Project(t.Context(), q, []string{"name"}, func(name *string, d []any) {
		if first == nil {
			first = name
			d[0] = name
		}
	})
	if err == nil || rows != nil || first == nil || *first != "first" {
		t.Fatalf("returned %v, error %v", rows, err)
	}
}

// TestChangingProjection keeps empty BLOBs distinct from NULL when a later row uses a binary destination.
func TestChangingProjection(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TEMPORARY TABLE variants(id INTEGER PRIMARY KEY, payload BLOB)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("INSERT INTO variants VALUES(1,'text'),(2,X'')"); err != nil {
		t.Fatal(err)
	}
	m := orm.Model[int]{Name: "variants", Columns: []string{"id", "payload"}}
	q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).OrderBy("id")
	type result struct {
		Text string
		Data binaryPayload
	}
	index := 0
	rows, err := orm.Project(t.Context(), q, []string{"payload"}, func(r *result, d []any) {
		if index == 0 {
			d[0] = &r.Text
		} else {
			d[0] = &r.Data
		}
		index++
	})
	if err != nil || len(rows) != 2 || rows[0].Text != "text" || rows[1].Data == nil || len(rows[1].Data) != 0 {
		t.Fatal(rows, err)
	}
}
