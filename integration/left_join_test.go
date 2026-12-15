package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestLeftJoinAs retains absent and filtered children without losing matching pairs.
func TestLeftJoinAs(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			for _, statement := range []string{
				"INSERT INTO monitors (id,name,enabled) VALUES (1,'many',true),(2,'filtered',true),(3,'absent',true),(4,'null',true)",
				"INSERT INTO checks (id,monitor_id,status) VALUES (1,1,'down'),(2,1,'down'),(3,2,'up'),(4,4,NULL)",
			} {
				if _, err := pool.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			var events []orm.Event
			db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{Observe: func(e orm.Event, _ time.Duration, _ error) { events = append(events, e) }}})
			left, right := dashboard.Monitor{}.Query(db), dashboard.Check{}.Query(db)
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			type owner struct{ Name string }
			type state struct {
				ID     *int64
				Status sql.NullString
			}
			rows, err := left.Where("id > ?", 0).LeftJoinAs[owner, state](t.Context(), m.ID, right.Where("status = ? OR status IS NULL", "down"), c.MonitorID)
			if err != nil || len(rows) != 5 {
				t.Fatal(rows, err)
			}
			if len(events) != 1 || events[0].Operation != "join" || events[0].Rows != 5 {
				t.Fatal(events)
			}
			counts := map[string]int{}
			for _, row := range rows {
				counts[row.Left.Name]++
				switch row.Left.Name {
				case "many":
					if row.Right.ID == nil || !row.Right.Status.Valid || row.Right.Status.String != "down" {
						t.Fatal(row)
					}
				case "filtered", "absent":
					if row.Right.ID != nil || row.Right.Status.Valid {
						t.Fatal(row)
					}
				case "null":
					if row.Right.ID == nil || row.Right.Status.Valid {
						t.Fatal(row)
					}
				}
			}
			if !reflect.DeepEqual(counts, map[string]int{"many": 2, "filtered": 1, "absent": 1, "null": 1}) {
				t.Fatal(counts)
			}
			type bytesState struct{ Status []byte }
			bytesRows, err := left.WhereID(3).LeftJoinAs[owner, bytesState](t.Context(), m.ID, right, c.MonitorID)
			if err != nil || len(bytesRows) != 1 || bytesRows[0].Right.Status != nil {
				t.Fatal(bytesRows, err)
			}
			type pointerState struct{ Status *string }
			pointerRows, err := left.WhereID(1).LeftJoinAs[owner, pointerState](t.Context(), m.ID, right, c.MonitorID)
			if err != nil || len(pointerRows) != 2 || pointerRows[0].Right.Status == nil || *pointerRows[0].Right.Status != "down" {
				t.Fatal(pointerRows, err)
			}
			type keyedOwner struct {
				ID   int64
				Name string
			}
			type keyedState struct {
				MonitorID *int64
				Status    *string
			}
			keyedRows, err := left.WhereID(1).LeftJoinAs[keyedOwner, keyedState](t.Context(), m.ID, right, c.MonitorID)
			if err != nil || len(keyedRows) != 2 {
				t.Fatal(keyedRows, err)
			}
			for _, row := range keyedRows {
				if row.Right.MonitorID == nil || *row.Right.MonitorID != row.Left.ID || row.Left.Name != "many" {
					t.Fatal(row)
				}
			}
			if rows, err := left.WhereID(99).LeftJoinAs[owner, state](t.Context(), m.ID, right, c.MonitorID); err != nil || len(rows) != 0 {
				t.Fatal(rows, err)
			}
			if pool.Stats().InUse != 0 {
				t.Fatal("left join leaked a cursor")
			}
		})
	}
}

// TestLeftJoinScopes keeps policy and soft deletion inside both mapped sources.
func TestLeftJoinScopes(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, _ := catalogFor(t, dialect)
		for _, statement := range []string{
			"ALTER TABLE accounts RENAME TO accounts_scoped",
			"INSERT INTO accounts_scoped (id,tenant_id,name,version,deleted_at) VALUES (1,1,'visible',0,NULL),(2,2,'other',0,NULL),(3,1,'deleted',0,'2026-01-01'),(4,1,'unmatched',0,NULL)",
			"INSERT INTO profiles (id,account_id,tenant_id,description) VALUES (1,1,2,'hidden'),(2,2,1,'visible'),(3,3,1,'deleted parent')",
		} {
			if _, err := pool.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: tenantPolicy, Table: func(_ string, logical string) (string, error) {
			if logical == "accounts" {
				return "accounts_scoped", nil
			}
			return logical, nil
		}}).Shard("1")
		type account struct{ Name string }
		type profile struct{ Description *string }
		rows, err := catalog.Account{}.Query(db).LeftJoinAs[account, profile](t.Context(), catalog.Account{}.Columns().ID, catalog.Profile{}.Query(db), catalog.Profile{}.Columns().AccountID)
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		for _, row := range rows {
			if row.Right.Description != nil || row.Left.Name != "visible" && row.Left.Name != "unmatched" {
				t.Fatal(row)
			}
		}
		type profileID struct{ ID int64 }
		type nullableAccount struct{ Name *string }
		reversed, err := catalog.Profile{}.Query(db).LeftJoinAs[profileID, nullableAccount](t.Context(), catalog.Profile{}.Columns().AccountID, catalog.Account{}.Query(db), catalog.Account{}.Columns().ID)
		if err != nil || len(reversed) != 2 {
			t.Fatal(reversed, err)
		}
		for _, row := range reversed {
			if row.Right.Name != nil {
				t.Fatal("hidden or deleted account escaped right scope", row)
			}
		}
	})
}

// TestLeftJoinValidation fails closed for invalid reports, sources and hook failures.
func TestLeftJoinValidation(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	left, right := dashboard.Monitor{}.Query(db), dashboard.Check{}.Query(db)
	m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
	type owner struct{ Name string }
	type state struct{ Status *string }
	type scalar struct{ Status string }
	type unknown struct{ Missing *string }
	checks := []struct {
		name string
		run  func() error
	}{
		{"scalar right field", func() error {
			_, err := left.LeftJoinAs[owner, scalar](t.Context(), m.ID, right, c.MonitorID)
			return err
		}},
		{"unknown right field", func() error {
			_, err := left.LeftJoinAs[owner, unknown](t.Context(), m.ID, right, c.MonitorID)
			return err
		}},
		{"unknown left field", func() error {
			_, err := left.LeftJoinAs[unknown, state](t.Context(), m.ID, right, c.MonitorID)
			return err
		}},
		{"left limit", func() error {
			_, err := left.Limit(1).LeftJoinAs[owner, state](t.Context(), m.ID, right, c.MonitorID)
			return err
		}},
		{"right order", func() error {
			_, err := left.LeftJoinAs[owner, state](t.Context(), m.ID, right.OrderBy("id"), c.MonitorID)
			return err
		}},
		{"left key", func() error {
			_, err := left.LeftJoinAs[owner, state](t.Context(), orm.Column[dashboard.Monitor, int64]{}, right, c.MonitorID)
			return err
		}},
		{"right key", func() error {
			_, err := left.LeftJoinAs[owner, state](t.Context(), m.ID, right, orm.Column[dashboard.Check, int64]{})
			return err
		}},
		{"different session", func() error {
			_, err := left.LeftJoinAs[owner, state](t.Context(), m.ID, dashboard.Check{}.Query(db.Shard("other")), c.MonitorID)
			return err
		}},
		{"left predicate", func() error {
			_, err := left.Where("missing = ?", 1).LeftJoinAs[owner, state](t.Context(), m.ID, right, c.MonitorID)
			return err
		}},
		{"right predicate", func() error {
			_, err := left.LeftJoinAs[owner, state](t.Context(), m.ID, right.Where("missing = ?", 1), c.MonitorID)
			return err
		}},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.run(); err == nil {
				t.Fatal("invalid left join accepted")
			}
		})
	}
	halt := errors.New("stop join")
	guarded := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Hooks: orm.Hooks{Before: func(context.Context, orm.DB, orm.Event) error { return halt }}})
	if rows, err := (dashboard.Monitor{}).Query(guarded).LeftJoinAs[owner, state](t.Context(), m.ID, dashboard.Check{}.Query(guarded), c.MonitorID); !errors.Is(err, halt) || rows != nil {
		t.Fatal(rows, err)
	}
}
