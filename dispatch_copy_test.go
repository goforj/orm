package orm

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"
)

// dispatchCopyObservation exercises both wrappers that own a private execution session.
func dispatchCopyObservation(cfg *Config, mode string, completed *int) {
	if mode == "observer" {
		cfg.Observers = []Observer{func(ctx context.Context, _ Event) (context.Context, func(Event, time.Duration, bool)) {
			return ctx, func(_ Event, _ time.Duration, _ bool) { (*completed)++ }
		}}
	}
	if mode == "observe-hook" {
		cfg.Hooks.Observe = func(Event, time.Duration, error) { (*completed)++ }
	}
}

// TestDispatchSessionCopyIsolation keeps routing local while child operations retain their pinned pool.
func TestDispatchSessionCopyIsolation(t *testing.T) {
	for _, mode := range []string{"normal", "observer", "observe-hook"} {
		t.Run(mode, func(t *testing.T) {
			pools := []*sql.DB{new(sql.DB), new(sql.DB)}
			selected, routes, completed, callbacks := 0, 0, 0, 0
			rejected := errors.New("route rejected")
			cfg := Config{Dialect: Postgres, Resolve: func(_ context.Context, route Route) (*sql.DB, error) {
				routes++
				if route.Table != "items" || route.Shard != "east" || route.Write != (selected == 1) {
					t.Fatal("unexpected route", route, selected)
				}
				if selected < 0 {
					return nil, rejected
				}
				return pools[selected], nil
			}}
			dispatchCopyObservation(&cfg, mode, &completed)
			db := Open(pools[0], cfg).Shard("east")
			var retained []DB
			for _, index := range []int{0, 1, -1, 0} {
				selected = index
				err := db.run(t.Context(), "items", "select", index == 1, false, func(ctx context.Context, d DB, _ *Event) error {
					callbacks++
					if !d.pinned || d.pool != pools[index] || d.primary != (index == 1) {
						t.Fatal("operation received the wrong pinned session", d)
					}
					retained = append(retained, d)
					return d.run(ctx, "children", "count", false, false, func(_ context.Context, child DB, _ *Event) error {
						if child != d {
							t.Fatal("child changed its pinned session")
						}
						return nil
					})
				})
				if index < 0 && !errors.Is(err, rejected) || index >= 0 && err != nil {
					t.Fatal(index, err)
				}
				if db.pinned || db.primary || db.pool != pools[0] {
					t.Fatal("execution changed the reusable session", db)
				}
			}
			if routes != 4 || callbacks != 3 || len(retained) != 3 {
				t.Fatal(routes, callbacks, len(retained))
			}
			if retained[0].pool != pools[0] || retained[1].pool != pools[1] || retained[2].pool != pools[0] {
				t.Fatal("a later execution changed a retained session")
			}
			want := 7
			if mode == "normal" {
				want = 0
			}
			if completed != want {
				t.Fatal("observation count", completed, want)
			}
		})
	}
}

// TestDispatchSimpleWriteCopyIsolation keeps policy, deletion and argument state out of reusable write scopes.
func TestDispatchSimpleWriteCopyIsolation(t *testing.T) {
	for _, mode := range []string{"normal", "observer", "observe-hook"} {
		for _, operation := range []string{"add", "column", "selection", "delete", "soft-delete", "restore"} {
			t.Run(mode+"/"+operation, func(t *testing.T) {
				connections := []*writeCaptureConn{{}, {}}
				pools := []*sql.DB{sql.OpenDB(batchConnector{conn: connections[0]}), sql.OpenDB(batchConnector{conn: connections[1]})}
				for _, pool := range pools {
					defer pool.Close()
				}
				selected, tenant, routes, completed := 0, 0, 0, 0
				rejected := errors.New("tenant rejected")
				cfg := Config{Dialect: Postgres, Resolve: func(_ context.Context, route Route) (*sql.DB, error) {
					routes++
					if route != (Route{Table: "items", Shard: "east", Write: true}) {
						t.Fatal(route)
					}
					return pools[selected], nil
				}, Policy: func(_ context.Context, _ Route) ([]Constraint, error) {
					if tenant < 0 {
						return nil, rejected
					}
					return []Constraint{{Column: "tenant", Value: tenant}}, nil
				}}
				dispatchCopyObservation(&cfg, mode, &completed)
				db := Open(pools[0], cfg).Shard("east")
				model := Model[int]{Name: "items", Columns: []string{"id", "value", "tenant", "deleted"}, Bind: func(row *int, dest []any) {
					for i := range dest {
						dest[i] = row
					}
				}, Values: func(row *int, dest []any) {
					for i := range dest {
						dest[i] = *row
					}
				}}
				if operation == "soft-delete" || operation == "restore" {
					model.Deleted = "deleted"
				}
				base := model.PrepareQuery[int, planQuery](nil)(db).WhereID(7)
				if operation == "restore" {
					base = base.OnlyDeleted()
				}
				original := base.Query
				selection := base.Select(BindColumn[int, int](&model, 1))
				for iteration, index := range []int{1, 0, -1, 1} {
					selected, tenant = max(0, index), iteration+10
					if index < 0 {
						tenant = -1
					}
					conn := connections[selected]
					conn.query, conn.args = "", nil
					var n int64
					var err error
					switch operation {
					case "add":
						n, err = base.Add(t.Context(), "value", 31)
					case "column":
						n, err = base.UpdateColumn(t.Context(), "value", 31)
					case "selection":
						n, err = selection.Update(t.Context(), 31)
					case "delete", "soft-delete":
						n, err = base.Delete(t.Context())
					case "restore":
						n, err = base.Restore(t.Context())
					}
					if !reflect.DeepEqual(base.Query, original) || !reflect.DeepEqual(selection.source, original) || base.single.args != nil || len(base.rules) != 0 || db.pinned || db.primary {
						t.Fatal("write changed its reusable scope or session")
					}
					if index < 0 {
						if n != 0 || !errors.Is(err, rejected) || conn.query != "" {
							t.Fatal("rejected policy reached the driver", n, err, conn.query)
						}
						continue
					}
					if err != nil || n != 1 {
						t.Fatal(n, err)
					}
					want := `UPDATE "items" SET "value"=$1 WHERE "id" = $2 AND "tenant" = $3`
					values := []any{int64(31), int64(7), int64(tenant)}
					switch operation {
					case "add":
						want = `UPDATE "items" SET "value"="value"+$1 WHERE "id" = $2 AND "tenant" = $3`
					case "delete":
						want = `DELETE FROM "items" WHERE "id" = $1 AND "tenant" = $2`
						values = values[1:]
					case "soft-delete", "restore":
						want = `UPDATE "items" SET "deleted"=$1 WHERE "id" = $2 AND "tenant" = $3 AND "deleted" IS NULL`
						if operation == "restore" {
							want = `UPDATE "items" SET "deleted"=$1 WHERE "id" = $2 AND "tenant" = $3 AND "deleted" IS NOT NULL`
							values[0] = nil
						} else if len(conn.args) > 0 {
							stamp, ok := conn.args[0].Value.(time.Time)
							if !ok || stamp.IsZero() {
								t.Fatal("missing soft deletion timestamp", conn.args)
							}
							values[0] = stamp
						}
					}
					if conn.query != want || len(conn.args) != len(values) {
						t.Fatal(conn.query, conn.args, want, values)
					}
					for i, value := range values {
						if !reflect.DeepEqual(conn.args[i].Value, value) {
							t.Fatal("binding", i, conn.args[i].Value, value)
						}
					}
				}
				want := 4
				if mode == "normal" {
					want = 0
				}
				if routes != 4 || completed != want {
					t.Fatal(routes, completed, want)
				}
			})
		}
	}
}
