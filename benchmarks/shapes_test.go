package benchmarks

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"gorm.io/gorm"
)

// TestQueryShapes compares actual results inside the same transaction, including a tie at the page boundary.
func TestQueryShapes(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			ctx := t.Context()
			db := nativeSession(tx)
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			monitors, checks := dashboard.Monitor{}.Query(db), dashboard.Check{}.Query(db)
			if err := tx.Exec("UPDATE checks SET status='down' WHERE monitor_id IN (2,3,4,33)").Error; err != nil {
				t.Fatal(err)
			}
			if err := tx.Exec("INSERT INTO checks(monitor_id,status) VALUES(33,'down')").Error; err != nil {
				t.Fatal(err)
			}

			type result struct{ MonitorID, Total int64 }
			var want []result
			if err := tx.Table("checks").Select("monitor_id, COUNT(*) AS total").Where("status = ?", "down").Group("monitor_id").Having("COUNT(*) >= ?", 2).Order("total DESC, monitor_id").Limit(3).Find(&want).Error; err != nil {
				t.Fatal(err)
			}
			var r result
			failed := checks.Filter(c.Status.Eq("down"))
			got, err := orm.GroupBy(failed, &r).Count(&r.Total).Having(orm.Gte(&r.Total, 2)).
				Sort(orm.Desc(&r.Total), orm.Asc(&r.MonitorID)).Limit(3).All(ctx)
			if err != nil || !slices.Equal(got, want) || !slices.Equal(got, []result{{33, 4}, {2, 3}, {3, 3}}) {
				t.Fatal(got, want, err)
			}

			ranked, err := failed.GroupBy(c.MonitorID).HavingAtLeast(2).OrderByCountDesc().Limit(3).Count(ctx)
			if err != nil || len(ranked) != len(want) {
				t.Fatal(ranked, err)
			}
			for i, row := range ranked {
				if row.Key.MonitorID != want[i].MonitorID || row.Count != want[i].Total {
					t.Fatal(row, want[i])
				}
			}

			// Each branch starts from the unmodified query. The common predicates apply to both.
			var ids []int64
			sub := tx.Table("checks").Select("monitor_id").Where("status = ?", "down")
			if err := tx.Table("monitors").Where("enabled = ? AND name LIKE ?", true, "se%").
				Where(tx.Where("id BETWEEN ? AND ?", 2, 3).Or("id = ?", 33)).
				Where("id IN (?)", sub).Order("id DESC").Offset(1).Limit(2).Pluck("id", &ids).Error; err != nil {
				t.Fatal(err)
			}
			selected := monitors.Filter(m.Enabled.Eq(true), orm.Like(m.Name, "se%"), orm.InQuery(m.ID, failed, c.MonitorID)).
				WhereAny(monitors.Filter(m.ID.Between(2, 3)), monitors.WhereID(33)).
				Sort(m.ID.Desc()).Offset(1).Limit(2)
			rows, err := selected.WithChecks().All(ctx)
			if err != nil || !slices.Equal(ids, []int64{3, 2}) || len(rows) != len(ids) {
				t.Fatal(ids, rows, err)
			}
			for i, row := range rows {
				if row.ID != ids[i] || len(row.Checks) != checksPerMonitor {
					t.Fatal(row)
				}
			}
			if n, err := monitors.Count(ctx); err != nil || n != seedRows {
				t.Fatal(n, err)
			}
		})
	}
}

// TestWindowReport keeps database-specific SQL explicit and verifies shared transaction visibility.
func TestWindowReport(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			type result struct{ MonitorID, ID int64 }
			const statement = `WITH ranked AS (
 SELECT monitor_id,id,ROW_NUMBER() OVER (PARTITION BY monitor_id ORDER BY id DESC) AS pos
 FROM checks WHERE (monitor_id,status) IN ((?,?),(?,?))
)
SELECT monitor_id,id FROM ranked WHERE pos=1 ORDER BY monitor_id`
			args := []any{2, "ok", 33, "ok"}
			var want, got []result
			if err := tx.Raw(statement, args...).Scan(&want).Error; err != nil {
				t.Fatal(err)
			}
			text := statement
			if d.Name() == "postgres" {
				text = strings.Replace(text, "((?,?),(?,?))", "(($1,$2),($3,$4))", 1)
			}
			err := nativeSession(tx).Raw(t.Context(), text, func(rows *sql.Rows) error {
				for rows.Next() {
					var v result
					if err := rows.Scan(&v.MonitorID, &v.ID); err != nil {
						return err
					}
					got = append(got, v)
				}
				return rows.Err()
			}, args...)
			if err != nil || len(got) != 2 || !slices.Equal(got, want) || got[0].MonitorID != 2 || got[1].MonitorID != 33 {
				t.Fatal(got, want, err)
			}
		})
	}
}

// BenchmarkTypedWorkloads includes selector construction, SQL execution and result checks for both clients.
func BenchmarkTypedWorkloads(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, operation := range []string{"subquery", "update"} {
			for _, api := range []string{"native", "gorm"} {
				b.Run(d.Name()+"/"+operation+"/"+api, func(b *testing.B) {
					tx := writeFixture(b, d)
					ctx := b.Context()
					db := nativeSession(tx)
					b.ReportAllocs()
					if operation == "update" {
						for b.Loop() {
							var n int64
							var err error
							if api == "native" {
								m := dashboard.Monitor{}.Columns()
								n, err = dashboard.Monitor{}.Query(db).Filter(m.ID.Between(1, 32)).
									Update(ctx, orm.Changes(m.LastStatus.Set("checked"), m.OwnerID.Add(1)))
							} else {
								result := tx.WithContext(ctx).Table("monitors").Where("id BETWEEN ? AND ?", 1, 32).
									Updates(map[string]any{"last_status": "checked", "owner_id": gorm.Expr("owner_id + ?", 1)})
								n, err = result.RowsAffected, result.Error
							}
							if err != nil || n != 32 {
								b.Fatal(n, err)
							}
						}
						var owner int64
						if err := tx.Table("monitors").Select("owner_id").Where("id = 1 AND last_status = ?", "checked").Row().Scan(&owner); err != nil || owner != int64(b.N+1) {
							b.Fatal(owner, b.N, err)
						}
						return
					}
					for b.Loop() {
						if api == "native" {
							m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
							child := dashboard.Check{}.Query(db).Filter(c.Status.Eq("ok"))
							rows, err := dashboard.Monitor{}.Query(db).
								Filter(m.Enabled.Eq(true), orm.InQuery(m.ID, child, c.MonitorID)).
								Sort(m.ID.Desc()).Limit(32).WithChecks().All(ctx)
							if err != nil || len(rows) != 32 || rows[0].ID != seedRows || len(rows[31].Checks) != checksPerMonitor {
								b.Fatal(len(rows), err)
							}
						} else {
							var rows []monitor
							child := tx.Table("checks").Select("monitor_id").Where("status = ?", "ok")
							err := tx.WithContext(ctx).Where("enabled = ? AND id IN (?)", true, child).
								Order("id DESC").Limit(32).Preload("Checks").Find(&rows).Error
							if err != nil || len(rows) != 32 || rows[0].ID != seedRows || len(rows[31].Checks) != checksPerMonitor {
								b.Fatal(len(rows), err)
							}
						}
					}
				})
			}
		}
	}
}

// BenchmarkSelectedUpdate changes the same 32 rows on every iteration, including on MySQL.
func BenchmarkSelectedUpdate(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"native", "gorm"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				tx := writeFixture(b, d)
				ctx, db := b.Context(), nativeSession(tx)
				ids := make([]int64, 32)
				for i := range ids {
					ids[i] = int64(i + 1)
				}
				enabled := true
				b.ReportAllocs()
				for b.Loop() {
					enabled = !enabled
					var n int64
					var err error
					if api == "native" {
						m := dashboard.Monitor{}.Columns()
						n, err = dashboard.Monitor{}.Query(db).WhereIDs(ids).
							Select(m.Enabled, m.OwnerID).Update(ctx, dashboard.Monitor{Enabled: enabled, OwnerID: nil})
					} else {
						result := tx.WithContext(ctx).Where("id IN ?", ids).Select("enabled", "owner_id").
							Updates(monitor{Enabled: enabled, OwnerID: nil})
						n, err = result.RowsAffected, result.Error
					}
					if err != nil || n != int64(len(ids)) {
						b.Fatal(n, err)
					}
				}
				var matched int
				if err := tx.Table("monitors").Select("COUNT(*)").Where("id IN ? AND enabled = ? AND owner_id IS NULL", ids, enabled).Row().Scan(&matched); err != nil || matched != len(ids) {
					b.Fatal(matched, err)
				}
			})
		}
	}
}

// TestQuerySemantics checks similar-looking calls whose result types or zero-value behavior differ.
func TestQuerySemantics(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			db := nativeSession(tx)
			ctx := t.Context()
			q := dashboard.Monitor{}.Query(db)
			m := dashboard.Monitor{}.Columns()
			checks := dashboard.Check{}.Query(db)
			c := dashboard.Check{}.Columns()

			// GORM counts groups. GoForj returns each group and its row count.
			var groups int64
			if err := tx.Table("checks").Group("monitor_id").Count(&groups).Error; err != nil {
				t.Fatal(err)
			}
			counts, err := checks.GroupBy(c.MonitorID).Count(ctx)
			if err != nil || groups != seedRows || int64(len(counts)) != groups {
				t.Fatal(groups, len(counts), err)
			}
			for i, row := range counts {
				if row.Key.MonitorID != int64(i+1) || row.Count != checksPerMonitor {
					t.Fatal(i, row)
				}
			}

			// Compare identical starting values on disjoint keys so the second update does real work.
			result := tx.Where("id IN ?", []int64{1, 2}).Select("enabled", "owner_id").Updates(monitor{Enabled: false, OwnerID: nil, Name: "ignore"})
			if result.Error != nil || result.RowsAffected != 2 {
				t.Fatal(result.RowsAffected, result.Error)
			}
			n, err := q.WhereIDs([]int64{3, 4}).Select(m.Enabled, m.OwnerID).Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil, Name: "ignore"})
			if err != nil || n != result.RowsAffected {
				t.Fatal(n, err)
			}
			var stored []monitor
			if err := tx.Where("id <= ?", 4).Order("id").Find(&stored).Error; err != nil || len(stored) != 4 {
				t.Fatal(stored, err)
			}
			for _, row := range stored {
				if row.Enabled || row.OwnerID != nil || row.Name != "seed" || row.LastStatus != "ready" {
					t.Fatal(row)
				}
			}

			var oldest, newest monitor
			if err := tx.Where("enabled = ?", false).First(&oldest).Error; err != nil {
				t.Fatal(err)
			}
			if err := tx.Where("enabled = ?", false).Last(&newest).Error; err != nil {
				t.Fatal(err)
			}
			disabled := q.Filter(m.Enabled.Eq(false))
			first, err := disabled.Sort(m.ID.Asc()).First(ctx)
			if err != nil || first.ID != oldest.ID || first.ID != 1 {
				t.Fatal(first, oldest, err)
			}
			last, err := disabled.Sort(m.ID.Desc()).First(ctx)
			if err != nil || last.ID != newest.ID || last.ID != 4 {
				t.Fatal(last, newest, err)
			}

			var distinct int64
			if err := tx.Table("monitors").Distinct("owner_id").Count(&distinct).Error; err != nil {
				t.Fatal(err)
			}
			owners, err := orm.DistinctValues[int64](ctx, q.Filter(m.OwnerID.IsNotNull()), "owner_id")
			if err != nil || int64(len(owners)) != distinct || distinct != seedRows-4 {
				t.Fatal(distinct, len(owners), err)
			}
		})
	}
}
