package benchmarks

import (
	"reflect"
	"slices"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	legacy "goforj.dev/orm/gorm"
	"goforj.dev/orm/gorm/examples/dashboard/uptime"
)

// BenchmarkFailureReport compares a page with filtered counts through the two generated APIs.
func BenchmarkFailureReport(b *testing.B) {
	type summary struct {
		ID       int64
		Name     string
		Failures int64
	}
	for _, d := range databaseDialects() {
		for _, backend := range []string{"goforj", "native", "report", "inferred"} {
			b.Run(d.Name()+"/"+backend, func(b *testing.B) {
				tx := writeFixture(b, d)
				if err := tx.Exec("UPDATE checks SET status='down' WHERE monitor_id>1").Error; err != nil {
					b.Fatal(err)
				}
				db := nativeSession(tx)
				ctx := b.Context()
				read := func() ([]summary, error) {
					if backend != "goforj" {
						m := dashboard.Monitor{}
						page := m.Query(db).Where("enabled = ?", true).OrderBy("id").Limit(32)
						failed := m.WithChecks().Where("status = ?", "down")
						if backend == "inferred" {
							return page.Report[summary]().WithCount(failed).All(ctx)
						}
						if backend == "report" {
							var r summary
							return page.Report(&r).WithCount(failed, &r.Failures).All(ctx)
						}
						return orm.ProjectWith[summary](ctx, page, failed.Count("Failures"))
					}
					m := uptime.Monitor{}
					page := m.Query(tx).Where("enabled = ?", true).OrderBy("id").Limit(32)
					failed := m.WithChecks().Where("status = ?", "down")
					return legacy.ProjectWith[summary](ctx, page, failed.Count("Failures"))
				}
				rows, err := read()
				if err != nil || len(rows) != 32 || rows[0].ID != 1 || rows[0].Failures != 0 || rows[31].ID != 32 || rows[31].Failures != checksPerMonitor {
					b.Fatal(rows, err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkGroupedReport compares a count per monitor on the same indexed check history.
func BenchmarkGroupedReport(b *testing.B) {
	type result struct {
		MonitorID int64
		Total     int64
	}
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "native", "model"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				tx := writeFixture(b, d)
				db := nativeSession(tx)
				ctx := b.Context()
				if api == "model" {
					read := func() ([]orm.Group[dashboard.Check], error) {
						c := dashboard.Check{}.Columns()
						return dashboard.Check{}.Query(db).Filter(c.Status.Eq("ok")).
							GroupBy(c.MonitorID).HavingAtLeast(2).Limit(32).Count(ctx)
					}
					got, err := read()
					if err != nil || len(got) != 32 {
						b.Fatal(got, err)
					}
					for i, r := range got {
						if r.Key.MonitorID != int64(i+1) || r.Count != checksPerMonitor {
							b.Fatal(i, r)
						}
					}
					b.ReportAllocs()
					for b.Loop() {
						if _, err := read(); err != nil {
							b.Fatal(err)
						}
					}
					return
				}
				text := "SELECT monitor_id,COUNT(*) FROM checks WHERE status=? GROUP BY monitor_id HAVING COUNT(*)>=? ORDER BY monitor_id LIMIT 32"
				if d.Name() == "postgres" {
					text = "SELECT monitor_id,COUNT(*) FROM checks WHERE status=$1 GROUP BY monitor_id HAVING COUNT(*)>=$2 ORDER BY monitor_id LIMIT 32"
				}
				read := func() ([]result, error) {
					switch api {
					case "native":
						var r result
						c := dashboard.Check{}.Columns()
						q := dashboard.Check{}.Query(db).Filter(c.Status.Eq("ok"))
						return q.Report(&r).GroupBy(c.MonitorID).Count(&r.Total).HavingAtLeast(2).OrderBy(&r.MonitorID).Limit(32).All(ctx)
					case "gorm":
						var out []result
						err := tx.WithContext(ctx).Table("checks").Select("monitor_id, COUNT(*) AS total").Where("status = ?", "ok").Group("monitor_id").Having("COUNT(*) >= ?", 2).Order("monitor_id").Limit(32).Find(&out).Error
						return out, err
					default:
						rows, err := tx.Statement.ConnPool.QueryContext(ctx, text, "ok", 2)
						if err != nil {
							return nil, err
						}
						defer rows.Close()
						out := make([]result, 0, 32)
						for rows.Next() {
							out = append(out, result{})
							r := &out[len(out)-1]
							if err := rows.Scan(&r.MonitorID, &r.Total); err != nil {
								return nil, err
							}
						}
						return out, rows.Err()
					}
				}
				got, err := read()
				if err != nil || len(got) != 32 {
					b.Fatal(got, err)
				}
				for i, r := range got {
					if r.MonitorID != int64(i+1) || r.Total != checksPerMonitor {
						b.Fatal(i, r)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkProjectionScan compares the two projection APIs with identical columns and ordering.
func BenchmarkProjectionScan(b *testing.B) {
	type card struct {
		ID   int64
		Name string
	}
	for _, d := range databaseDialects() {
		for _, api := range []string{"project", "report"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				tx := writeFixture(b, d)
				ctx, db := b.Context(), nativeSession(tx)
				m := dashboard.Monitor{}.Columns()
				read := func() ([]card, error) {
					q := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc()).Limit(32)
					if api == "project" {
						return orm.ProjectWith[card](ctx, q)
					}
					return q.Report[card]().All(ctx)
				}
				rows, err := read()
				if err != nil || len(rows) != 32 {
					b.Fatal(rows, err)
				}
				for i, row := range rows {
					if row.ID != int64(i+1) || row.Name == "" {
						b.Fatal(row)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkReportBinding compares the same count, maximum, tie break and row layout.
func BenchmarkReportBinding(b *testing.B) {
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			tx := writeFixture(b, d)
			ctx := b.Context()
			c := dashboard.Check{}.Columns()
			checks := dashboard.Check{}.Query(nativeSession(tx)).Filter(c.Status.Eq("ok"))
			type result struct{ MonitorID, Count, MaxID int64 }
			var sample result
			explicit := func() ([]result, error) {
				return checks.Report(&sample).GroupBy(c.MonitorID).Count(&sample.Count).MaxAs(c.ID, &sample.MaxID).
					Having(&sample.Count, orm.GE, 2).OrderByDesc(&sample.Count).OrderBy(&sample.MonitorID).Limit(32).All(ctx)
			}
			inferred := func() ([]result, error) {
				return checks.Report[result]().GroupBy(c.MonitorID).Count().Max(c.ID).
					HavingAtLeast(2).OrderByCountDesc().Limit(32).All(ctx)
			}
			gormRead := func() ([]result, error) {
				var rows []result
				err := tx.WithContext(ctx).Table("checks").Select("monitor_id, COUNT(*) AS count, MAX(id) AS max_id").
					Where("status = ?", "ok").Group("monitor_id").Having("COUNT(*) >= ?", 2).
					Order("COUNT(*) DESC, monitor_id").Limit(32).Find(&rows).Error
				return rows, err
			}
			want, err := gormRead()
			if err != nil || len(want) != 32 {
				b.Fatal(want, err)
			}
			for _, test := range []struct {
				name string
				read func() ([]result, error)
			}{{"explicit", explicit}, {"inferred", inferred}, {"gorm", gormRead}} {
				b.Run(test.name, func(b *testing.B) {
					got, err := test.read()
					if err != nil || !slices.Equal(got, want) {
						b.Fatal(got, want, err)
					}
					b.ReportAllocs()
					for b.Loop() {
						if _, err := test.read(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

// BenchmarkComputedReport verifies both binding styles select the same 32 rows before timing them.
func BenchmarkComputedReport(b *testing.B) {
	type summary struct {
		ID          int64
		Name        string
		OwnerID     int64
		ChecksCount int64
		ChecksMaxID *int64
	}
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			tx := writeFixture(b, d)
			ctx, db := b.Context(), nativeSession(tx)
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			page := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc()).Limit(32)
			ok := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("ok"))
			var target summary
			explicit := func() ([]summary, error) {
				return page.Report(&target).Field(m.Name.Upper(), &target.Name).OrDefault(m.OwnerID, 0, &target.OwnerID).
					WithCount(ok, &target.ChecksCount).WithMax(ok, c.ID, &target.ChecksMaxID).All(ctx)
			}
			inferred := func() ([]summary, error) {
				return page.Report[summary]().Field(m.Name.Upper()).OrDefault(m.OwnerID, 0).
					WithCount(ok).WithMax(ok, c.ID).All(ctx)
			}
			want, err := explicit()
			if err != nil || len(want) != 32 || want[0].ChecksMaxID == nil || want[0].ChecksCount != checksPerMonitor || want[0].Name != "SEED" {
				b.Fatal(want, err)
			}
			for _, test := range []struct {
				name string
				read func() ([]summary, error)
			}{{"explicit", explicit}, {"inferred", inferred}} {
				b.Run(test.name, func(b *testing.B) {
					if rows, err := test.read(); err != nil || !reflect.DeepEqual(rows, want) {
						b.Fatal(rows, err)
					}
					b.ReportAllocs()
					for b.Loop() {
						if _, err := test.read(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
