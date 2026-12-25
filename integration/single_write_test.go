package integration_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestSingleInsertPublication keeps privately staged rows hidden until operation hooks succeed.
func TestSingleInsertPublication(t *testing.T) {
	for _, returning := range []bool{false, true} {
		t.Run(map[bool]string{false: "insert", true: "returning"}[returning], func(t *testing.T) {
			pool := poolFor(t, orm.SQLite)
			veto := errors.New("reject create")
			reject := true
			db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error {
				if reject && e.Operation == "create" {
					return veto
				}
				return nil
			}}})
			q := db.Query[dashboard.Monitor]()
			row := dashboard.Monitor{Name: "private", Enabled: true, LastStatus: "ready"}
			original := row
			insert := func() error {
				if returning {
					got, err := q.InsertReturning(t.Context(), row)
					if err == nil {
						row = got
					} else if !reflect.DeepEqual(got, dashboard.Monitor{}) {
						t.Fatal("failed insert returned a staged row", got)
					}
					return err
				}
				return q.Insert(t.Context(), &row)
			}
			if err := insert(); !errors.Is(err, veto) || !reflect.DeepEqual(row, original) {
				t.Fatal(row, err)
			}
			if n, err := q.Count(t.Context()); err != nil || n != 0 {
				t.Fatal("rejected insert persisted", n, err)
			}
			reject = false
			if err := insert(); err != nil || row.ID == 0 {
				t.Fatal(row, err)
			}
		})
	}
}

// TestUpdateAssignmentSQL keeps quoted increments and reusable bindings identical across dialects.
func TestUpdateAssignmentSQL(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		var log bytes.Buffer
		db := orm.Open(pool, orm.Config{Dialect: dialect, Logger: orm.NewConsoleLogger(&log)})
		q := db.Query[dashboard.Check]()
		row := dashboard.Check{MonitorID: 3, Status: "before"}
		if err := q.Insert(t.Context(), &row); err != nil {
			t.Fatal(err)
		}
		fields := dashboard.Checks()
		change := fields.MonitorID.Add(2).And(fields.Status.Set("after"))
		mark, first, second, third := "\"", "?", "?", "?"
		if dialect == orm.MySQL {
			mark = "`"
		}
		if dialect == orm.Postgres {
			first, second, third = "$1", "$2", "$3"
		}
		want := "UPDATE " + mark + "checks" + mark + " SET " + mark + "monitor_id" + mark + "=" + mark + "monitor_id" + mark + "+" + first + "," + mark + "status" + mark + "=" + second + " WHERE " + mark + "id" + mark + " = " + third
		for range 2 {
			log.Reset()
			if n, err := q.WhereID(row.ID).Update(t.Context(), change); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if !strings.Contains(log.String(), want) {
				t.Fatalf("statement %q does not contain %q", log.String(), want)
			}
		}
		got, err := q.ByID(t.Context(), row.ID)
		if err != nil || got.MonitorID != 7 || got.Status != "after" {
			t.Fatal(got, err)
		}
	})
}
