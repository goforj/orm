package isolated

import (
	"errors"
	"runtime"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"gorm.io/gorm"
)

// summary is the same two-column projection for both clients.
type summary struct {
	ID   int64
	Name string
}

// build uses empty results for APIs that compile only when dispatched.
func (c clients) build(kind, api string) operation {
	dry := c.g.Session(&gorm.Session{DryRun: true})
	switch kind {
	case "filter":
		if api == "native" {
			return func() error {
				text, n, err := dashboard.Monitor{}.Query(c.native).Where("enabled = ?", true).Where("id > ?", 1).OrderBy("name").Inspect(c.ctx)
				if err != nil {
					return err
				}
				if text == "" || n != 2 {
					return errors.New("missing filter")
				}
				return nil
			}
		}
		return func() error {
			result := dry.Where("enabled = ?", true).Where("id > ?", 1).Order("name").Find(&[]monitor{})
			if result.Error != nil {
				return result.Error
			}
			if result.Statement.SQL.Len() == 0 || len(result.Statement.Vars) != 2 {
				return errors.New("missing filter")
			}
			return nil
		}
	case "relationships":
		if api == "native" {
			return func() error {
				q := dashboard.Monitor{}.Query(c.native).WithChecks(dashboard.Check{}.WithNotes())
				runtime.KeepAlive(q)
				return nil
			}
		}
		return func() error {
			q := c.g.Preload("Checks.Notes", "owner_kind = ?", "check")
			runtime.KeepAlive(q)
			return q.Error
		}
	case "projection":
		if api == "native" {
			return func() error {
				_, err := orm.ProjectWith[summary](c.ctx, dashboard.Monitor{}.Query(c.native))
				return err
			}
		}
		return func() error { return c.g.Model(&monitor{}).Select("id", "name").Find(&[]summary{}).Error }
	case "join":
		if api == "native" {
			return func() error {
				_, err := orm.Join(c.ctx, dashboard.Monitor{}.Query(c.native), "id", dashboard.Check{}.Query(c.native), "monitor_id")
				return err
			}
		}
		return func() error {
			return c.g.Model(&monitor{}).Select("monitors.*, checks.*").Joins("JOIN checks ON checks.monitor_id = monitors.id").Find(&[]monitor{}).Error
		}
	default:
		panic(kind)
	}
}

// BenchmarkBuild separates pure construction from projection and join dispatch.
func BenchmarkBuild(b *testing.B) {
	for _, kind := range []string{"filter", "relationships", "projection", "join"} {
		for _, api := range order("gorm", "native") {
			b.Run(kind+"/"+api, func(b *testing.B) { measure(b, open(b, dataset(0, 0, 1)).build(kind, api)) })
		}
	}
}

// lookup fetches a single primary key across the same driver boundary.
func (c clients) lookup(api string) operation {
	switch api {
	case "native":
		return func() error {
			m, err := dashboard.Monitor{}.Query(c.native).ByID(c.ctx, 1)
			return checkID(m.ID, err)
		}
	case "gorm":
		return func() error {
			var m monitor
			err := c.g.Take(&m, 1).Error
			return checkID(m.ID, err)
		}
	case "sql":
		return func() error {
			var m monitor
			err := c.pool.QueryRowContext(c.ctx, "SELECT * FROM monitors WHERE id = ? LIMIT 1", 1).Scan(&m.ID, &m.Name, &m.Enabled, &m.LastStatus, &m.OwnerID)
			return checkID(m.ID, err)
		}
	default:
		panic(api)
	}
}

// checkID verifies that the lookup found exactly the fixture key or the update touched one row.
func checkID(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("expected one matching row")
	}
	return nil
}

// update measures statement construction and argument conversion without a storage engine.
func (c clients) update(api string) operation {
	switch api {
	case "native":
		return func() error {
			return checkID(dashboard.Monitor{}.Query(c.native).WhereID(1).UpdateColumn(c.ctx, "last_status", "down"))
		}
	case "gorm":
		return func() error {
			r := c.g.Model(&monitor{}).Where("id = ?", 1).UpdateColumn("last_status", "down")
			return checkID(r.RowsAffected, r.Error)
		}
	case "sql":
		return func() error {
			r, err := c.pool.ExecContext(c.ctx, "UPDATE monitors SET last_status = ? WHERE id = ?", "down", 1)
			if err != nil {
				return err
			}
			return checkID(r.RowsAffected())
		}
	default:
		panic(api)
	}
}

// BenchmarkDispatch measures a single operation on an already initialized pool.
func BenchmarkDispatch(b *testing.B) {
	for _, api := range order("sql", "gorm", "native") {
		b.Run("lookup/"+api, func(b *testing.B) { measure(b, open(b, dataset(1, 0, 1)).lookup(api)) })
		b.Run("update/"+api, func(b *testing.B) { measure(b, open(b, dataset(1, 0, 1)).update(api)) })
	}
}

// BenchmarkParallel reports collection frequency and total pause time per unit of work.
func BenchmarkParallel(b *testing.B) {
	for _, work := range []string{"lookup", "read-update"} {
		for _, api := range order("sql", "gorm", "native") {
			b.Run(work+"/"+api, func(b *testing.B) {
				c := open(b, dataset(1, 0, 1))
				read, write := c.lookup(api), c.update(api)
				op := read
				if work == "read-update" {
					op = func() error {
						if err := read(); err != nil {
							return err
						}
						return write()
					}
				}
				if err := op(); err != nil {
					b.Fatal(err)
				}
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				b.ReportAllocs()
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					for pb.Next() {
						if err := op(); err != nil {
							b.Error(err)
							return
						}
					}
				})
				b.StopTimer()
				runtime.ReadMemStats(&after)
				b.ReportMetric(float64(after.NumGC-before.NumGC)*1e6/float64(b.N), "GC/Mop")
				b.ReportMetric(float64(after.PauseTotalNs-before.PauseTotalNs)/float64(b.N), "pause-ns/op")
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "ops/s")
			})
		}
	}
}

// TestDispatch ensures each benchmark reaches its intended boundary.
func TestDispatch(t *testing.T) {
	for _, api := range order("sql", "gorm", "native") {
		t.Run(api, func(t *testing.T) {
			f := dataset(1, 0, 1)
			calls := 0
			f.record = func(_ string, _ int) { calls++ }
			c := open(t, f)
			for _, op := range []operation{c.lookup(api), c.update(api)} {
				if err := op(); err != nil {
					t.Fatal(err)
				}
			}
			if calls != 2 {
				t.Fatal(calls)
			}
			if api == "sql" {
				return
			}
			f.monitors.rows = nil
			for _, kind := range []string{"filter", "relationships", "projection", "join"} {
				calls = 0
				if err := c.build(kind, api)(); err != nil {
					t.Fatal(err)
				}
				expected := 0
				if kind == "projection" || kind == "join" {
					expected = 1
				}
				if calls != expected {
					t.Fatal(kind, calls)
				}
			}
		})
	}
}

// TestFilterAllocations catches heap escapes from parsing uncommon expressions on plain queries.
func TestFilterAllocations(t *testing.T) {
	build := open(t, dataset(0, 0, 1)).build("filter", "native")
	allocations := testing.AllocsPerRun(100, func() {
		if err := build(); err != nil {
			t.Fatal(err)
		}
	})
	if allocations > 8 {
		t.Fatalf("plain two-filter query allocated %.0f times, want at most 8", allocations)
	}
}
