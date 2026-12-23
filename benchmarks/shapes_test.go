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
			got, err := failed.Report(&r).GroupBy(c.MonitorID).Count(&r.Total).HavingAtLeast(2).
				OrderByDesc(&r.Total).OrderBy(&r.MonitorID).Limit(3).All(ctx)
			if err != nil || !slices.Equal(got, want) || !slices.Equal(got, []result{{33, 4}, {2, 3}, {3, 3}}) {
				t.Fatal(got, want, err)
			}

			type summary struct{ MonitorID, Count, MaxID int64 }
			var expected []summary
			if err := tx.Table("checks").Select("monitor_id, COUNT(*) AS count, MAX(id) AS max_id").
				Where("status = ?", "down").Group("monitor_id").Having("COUNT(*) >= ?", 2).
				Order("COUNT(*) DESC, monitor_id").Limit(3).Find(&expected).Error; err != nil {
				t.Fatal(err)
			}
			summaries, err := failed.Report[summary]().GroupBy(c.MonitorID).Count().Max(c.ID).
				HavingAtLeast(2).OrderByCountDesc().Limit(3).All(ctx)
			if err != nil || len(summaries) != len(want) || !slices.Equal(summaries, expected) {
				t.Fatal(summaries, expected, err)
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
			selected := monitors.Filter(m.Enabled.Eq(true), m.Name.Like("se%"), m.ID.InQuery(failed, c.MonitorID)).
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
			projected, err := nativeSession(tx).RawAs[result](t.Context(), text, args...)
			if err != nil || !slices.Equal(projected, want) {
				t.Fatal(projected, want, err)
			}
			err = nativeSession(tx).Raw(t.Context(), text, func(rows *sql.Rows) error {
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
									Update(ctx, m.LastStatus.Set("checked").And(m.OwnerID.Add(1)))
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
								Filter(m.Enabled.Eq(true), m.ID.InQuery(child, c.MonitorID)).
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
			type totals struct{ Owners int64 }
			var r totals
			report, err := q.Report(&r).CountDistinct(m.OwnerID, &r.Owners).All(ctx)
			if err != nil || len(report) != 1 || report[0].Owners != distinct {
				t.Fatal(report, distinct, err)
			}
			owners, err := m.OwnerID.From(q.Filter(m.OwnerID.IsNotNull())).Distinct(ctx)
			if err != nil || int64(len(owners)) != distinct || distinct != seedRows-4 {
				t.Fatal(distinct, len(owners), err)
			}
		})
	}
}

// TestJoinVisibility checks multiplicity and unmatched parents against a filtered GORM join.
func TestJoinVisibility(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			ctx, db := t.Context(), nativeSession(tx)
			if err := tx.Exec("UPDATE checks SET status = 'down' WHERE monitor_id = 1").Error; err != nil {
				t.Fatal(err)
			}
			type parent struct{ ID int64 }
			type match struct{ MonitorID *int64 }
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			left := dashboard.Monitor{}.Query(db).Filter(m.ID.In(1, 2))
			right := dashboard.Check{}.Query(db).Filter(c.Status.Eq("down"))
			for _, kind := range []string{"INNER", "LEFT"} {
				var want []int64
				err := tx.Table("monitors").Joins(kind+" JOIN checks ON checks.monitor_id = monitors.id AND checks.status = ?", "down").
					Where("monitors.id IN ?", []int64{1, 2}).Order("monitors.id").Pluck("monitors.id", &want).Error
				if err != nil {
					t.Fatal(err)
				}
				var rows []orm.Joined[parent, match]
				if kind == "LEFT" {
					rows, err = left.LeftJoinAs[parent, match](ctx, m.ID, right, c.MonitorID)
				} else {
					full, joinErr := left.Join(ctx, m.ID, right, c.MonitorID)
					if joinErr != nil || len(full) != len(want) {
						t.Fatal(full, want, joinErr)
					}
					for i, pair := range full {
						if pair.Left.ID != want[i] || pair.Right.MonitorID != pair.Left.ID || pair.Right.Status != "down" {
							t.Fatal(pair, want)
						}
					}
					rows, err = left.InnerJoinAs[parent, match](ctx, m.ID, right, c.MonitorID)
				}
				if err != nil {
					t.Fatal(err)
				}
				var got []int64
				for _, row := range rows {
					if row.Left.ID == 2 && row.Right.MonitorID != nil || row.Left.ID == 1 && (row.Right.MonitorID == nil || *row.Right.MonitorID != 1) {
						t.Fatal(row)
					}
					got = append(got, row.Left.ID)
				}
				slices.Sort(got)
				expected := []int64{1, 1, 1}
				if kind == "LEFT" {
					expected = append(expected, 2)
				}
				if !slices.Equal(got, expected) || !slices.Equal(got, want) {
					t.Fatal(kind, got, want)
				}
			}
		})
	}
}

// TestColumnReads compares projected values and page boundaries inside the same transaction.
func TestColumnReads(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			ctx := t.Context()
			if err := tx.Exec("UPDATE monitors SET name='edge' WHERE id IN (2,4)").Error; err != nil {
				t.Fatal(err)
			}
			m := dashboard.Monitor{}.Columns()
			q := dashboard.Monitor{}.Query(nativeSession(tx)).Filter(m.ID.Between(1, 4))
			base := tx.Model(&monitor{}).Where("id BETWEEN ? AND ?", 1, 4).Session(&gorm.Session{})
			var names []string
			if err := base.Order("id").Pluck("name", &names).Error; err != nil {
				t.Fatal(err)
			}
			got, err := m.Name.From(q.Sort(m.ID.Asc())).All(ctx)
			if err != nil || !slices.Equal(got, names) || !slices.Equal(names, []string{"seed", "edge", "seed", "edge"}) {
				t.Fatal(got, names, err)
			}
			var unique []string
			if err := base.Distinct("name").Order("name").Pluck("name", &unique).Error; err != nil {
				t.Fatal(err)
			}
			distinct, err := m.Name.From(q.Sort(m.Name.Asc())).Distinct(ctx)
			if err != nil || !slices.Equal(distinct, unique) || len(unique) != 2 {
				t.Fatal(distinct, unique, err)
			}
			var total int64
			if err := base.Count(&total).Error; err != nil {
				t.Fatal(err)
			}
			count, err := q.Count(ctx)
			if err != nil || count != 4 || count != total {
				t.Fatal(count, total, err)
			}
			var page []monitor
			if err := base.Order("id DESC").Offset(1).Limit(2).Preload("Checks", "status = ?", "ok").Find(&page).Error; err != nil {
				t.Fatal(err)
			}
			c := dashboard.Check{}.Columns()
			path := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("ok"))
			rows, n, err := q.With(path).Sort(m.ID.Desc()).Offset(1).Limit(2).AllWithCount(ctx)
			if err != nil || n != total || len(rows) != 2 || len(page) != 2 {
				t.Fatal(rows, page, n, err)
			}
			for i, row := range rows {
				if row.ID != int64(3-i) || row.ID != page[i].ID || len(row.Checks) != checksPerMonitor || len(page[i].Checks) != len(row.Checks) {
					t.Fatal(row, page[i])
				}
			}
			var one monitor
			if err := base.Where("id = ?", 2).Take(&one).Error; err != nil {
				t.Fatal(err)
			}
			byID, err := q.ByID(ctx, 2)
			if err != nil || byID.ID != one.ID || byID.Name != one.Name || one.Name != "edge" {
				t.Fatal(byID, one, err)
			}
			name, err := m.Name.From(q.WhereID(2)).First(ctx)
			if err != nil || name != one.Name {
				t.Fatal(name, err)
			}
			var stats struct {
				Total     int64
				Mean      float64
				Names     int64
				Different int64
			}
			if err := base.Select("SUM(id) AS total, AVG(id) AS mean, COUNT(name) AS names, COUNT(DISTINCT name) AS different").Scan(&stats).Error; err != nil {
				t.Fatal(err)
			}
			ids := m.ID.From(q)
			if sum, err := ids.Sum(ctx); err != nil || sum == nil || *sum != stats.Total || *sum != 10 {
				t.Fatal(sum, stats, err)
			}
			if avg, err := ids.Avg(ctx); err != nil || avg == nil || *avg != stats.Mean || *avg != 2.5 {
				t.Fatal(avg, stats, err)
			}
			if n, err := m.Name.From(q).Count(ctx); err != nil || n != stats.Names || n != 4 {
				t.Fatal(n, stats, err)
			}
			if n, err := m.Name.From(q).CountDistinct(ctx); err != nil || n != stats.Different || n != 2 {
				t.Fatal(n, stats, err)
			}
			var maxID int64
			if err := base.Select("MAX(id)").Scan(&maxID).Error; err != nil {
				t.Fatal(err)
			}
			maximum, err := m.ID.From(q).Max(ctx)
			if err != nil || maximum == nil || *maximum != maxID || maxID != 4 {
				t.Fatal(maximum, maxID, err)
			}
		})
	}
}

// TestWriteParity uses disjoint generated keys and checks stored values after each operation.
func TestWriteParity(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			ctx := t.Context()
			q := dashboard.Monitor{}.Query(nativeSession(tx))
			m := dashboard.Monitor{}.Columns()
			a := []dashboard.Monitor{{Name: "edge", Enabled: true}, {Name: "worker"}}
			b := []monitor{{Name: "edge", Enabled: true}, {Name: "worker"}}
			if err := q.InsertMany(ctx, a); err != nil {
				t.Fatal(err)
			}
			if err := tx.CreateInBatches(&b, 2).Error; err != nil {
				t.Fatal(err)
			}
			for i := range a {
				if a[i].ID <= seedRows || b[i].ID <= seedRows || a[i].ID == b[i].ID {
					t.Fatal(a, b)
				}
				if err := q.UpdateOne(ctx, a[i].ID, m.LastStatus.Set("down")); err != nil {
					t.Fatal(err)
				}
				if err := tx.Model(&b[i]).Update("last_status", "down").Error; err != nil {
					t.Fatal(err)
				}
				got, err := q.ByID(ctx, a[i].ID)
				if err != nil {
					t.Fatal(err)
				}
				var want monitor
				if err := tx.First(&want, b[i].ID).Error; err != nil {
					t.Fatal(err)
				}
				if got.Name != want.Name || got.Name != a[i].Name || got.Enabled != want.Enabled || got.LastStatus != want.LastStatus || got.LastStatus != "down" {
					t.Fatal(got, want)
				}
			}
			deleted, err := q.WhereID(a[0].ID).Delete(ctx)
			result := tx.Delete(&b[0])
			if err != nil || result.Error != nil || deleted != 1 || deleted != result.RowsAffected {
				t.Fatal(deleted, err, result.Error)
			}
			for i := range a {
				found, err := q.WhereID(a[i].ID).Exists(ctx)
				var n int64
				if e := tx.Model(&monitor{}).Where("id = ?", b[i].ID).Count(&n).Error; e != nil {
					t.Fatal(e)
				}
				if err != nil || found != (n == 1) || found != (i == 1) {
					t.Fatal(i, found, n, err)
				}
			}
		})
	}
}
