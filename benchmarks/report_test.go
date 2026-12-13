package benchmarks

import (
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
		for _, backend := range []string{"goforj", "native", "scan"} {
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
						if backend == "scan" {
							var r summary
							var rows []summary
							err := page.Report(&r).WithCount(failed, &r.Failures).Scan(ctx, &rows)
							return rows, err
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
						var rows []result
						err := q.Report(&r).GroupBy(c.MonitorID).Count(&r.Total).Having(orm.Gte(&r.Total, 2)).Sort(orm.Asc(&r.MonitorID)).Limit(32).Scan(ctx, &rows)
						return rows, err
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
		for _, api := range []string{"project", "scan"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				tx := writeFixture(b, d)
				ctx, db := b.Context(), nativeSession(tx)
				m := dashboard.Monitor{}.Columns()
				read := func() ([]card, error) {
					q := dashboard.Monitor{}.Query(db).Sort(m.ID.Asc()).Limit(32)
					if api == "project" {
						return orm.ProjectWith[card](ctx, q)
					}
					var rows []card
					err := q.Scan(ctx, &rows)
					return rows, err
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
