package integration_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// reportDB snapshots seeded checks because MySQL cannot reopen a temporary table
// for two correlated expressions in the same statement.
func reportDB(t *testing.T, pool *sql.DB, cfg orm.Config) orm.DB {
	t.Helper()
	if cfg.Dialect == orm.MySQL {
		table := "report_checks_" + strings.ToLower(rand.Text())
		if _, err := pool.Exec("CREATE TABLE " + table + " AS SELECT * FROM checks"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
		cfg.Table = func(_, name string) (string, error) {
			if name == "checks" {
				return table, nil
			}
			return name, nil
		}
	}
	return orm.Open(pool, cfg)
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
			var rows []summary
			base := q.WithCount(down).WithExists(down)
			err := base.WithSum(down, c.ID).WithMin(down, c.ID).WithMax(down, c.ID).WithAvg(down, c.ID).Scan(ctx, &rows)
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
			var labels []label
			err = q.WithCount(down).Scan(ctx, &labels, m.Name.Upper().SelectAs(&sampleLabel, &sampleLabel.Title))
			if err != nil || !reflect.DeepEqual(labels, []label{{"FIRST", 2}, {"SECOND", 0}}) {
				t.Fatal(labels, err)
			}
			type counts struct {
				ChecksExists bool
				ChecksCount  int64
			}
			var short []counts
			if err := base.Scan(ctx, &short); err != nil || !reflect.DeepEqual(short, []counts{{true, 2}, {}}) {
				t.Fatal(short, err)
			}
			type result struct {
				HasFailures bool
				Last        *int64
			}
			var sample result
			var aliases []result
			err = q.Report(&sample).WithExists(down, &sample.HasFailures).WithMax(down, orm.As(c.ID, &sample.Last)).Scan(ctx, &aliases)
			if err != nil || !reflect.DeepEqual(aliases, []result{{true, &three}, {}}) || sample != (result{}) {
				t.Fatal(aliases, err, sample)
			}
		})
	}
}

// TestScanErrors ensures invalid bindings cannot silently change a query or replace caller data.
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
	rows := []row{{"original", 42}}
	for i, dest := range []any{nil, rows, (*[]row)(nil), &r, new([]int64), new([]*row), new([]struct{}), new([]struct{ Missing int })} {
		if err := q.Scan(ctx, dest); err == nil {
			t.Fatalf("accepted destination %d", i)
		}
	}
	for i, report := range []orm.Report[dashboard.Monitor]{
		{}, q.Report(nil), q.Report(&r.Name), q.Report((*row)(nil)), q.Report(new(struct{ Name string })),
		base.WithCount(path, &other.Total), base.WithCount(path, nil), base.WithCount(path, &r.Total, &r.Total),
		base.WithCount(nil, &r.Total), base.WithCount(orm.Path[dashboard.Monitor, dashboard.Check]{}, &r.Total),
		base.WithCount(path, &r.Total).WithCount(path, &r.Total), q.WithCount(path.Named("")),
		base.WithSum(path, nil), base.WithMin(path, m.ID), base.WithAvg(path, orm.Column[dashboard.Check, int64]{}),
		base.WithMax(path, (*orm.Column[dashboard.Check, int64])(nil)), base.WithMax(path, c.ID.As(&other.Total)),
		count.GroupBy(nil), count.GroupBy(m.ID), count.GroupBy(m.Name, m.ID), count.GroupBy(m.Name, m.Name),
		count.GroupBy(m.Name).GroupBy(m.Name), base.GroupBy(m.Name), count.WithCount(path),
		q.WithChecks().Report(&r).WithCount(path, &r.Total), q.Limit(1).Report(&r).Count(&r.Total),
		q.Limit(-1).Report(&r).WithCount(path, &r.Total), base.WithCount(path.Limit(1), &r.Total),
	} {
		if err := report.Scan(ctx, &rows); err == nil || !reflect.DeepEqual(rows, []row{{"original", 42}}) {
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

// TestScanAtomic verifies that late conversion and hook failures preserve the previous slice.
func TestScanAtomic(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'1',true,'up'),(2,'bad',true,'down')"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	m := dashboard.Monitor{}.Columns()
	q := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc())
	type row struct{ Name int }
	type results []row
	rows := results{{42}}
	if err := q.Scan(ctx, &rows); err == nil || !reflect.DeepEqual(rows, results{{42}}) {
		t.Fatal(rows, err)
	}
	original := []vetoRow{{42}}
	if err := q.Scan(ctx, &original); !errors.Is(err, errVeto) || !reflect.DeepEqual(original, []vetoRow{{42}}) {
		t.Fatal(original, err)
	}
	if err := q.Limit(1).Scan(ctx, &rows); err != nil || !reflect.DeepEqual(rows, results{{1}}) {
		t.Fatal(rows, err)
	}
	if err := q.Limit(0).Scan(ctx, &rows); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
