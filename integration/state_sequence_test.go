package integration_test

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// storedMonitors bypasses the ORM so matching errors in readers and writers cannot hide a changed neighbor.
func storedMonitors(t *testing.T, pool *sql.DB) map[string]dashboard.Monitor {
	t.Helper()
	rows, err := pool.QueryContext(t.Context(), "SELECT id,name,enabled,last_status,owner_id FROM monitors")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := make(map[string]dashboard.Monitor)
	for rows.Next() {
		var row dashboard.Monitor
		if err := rows.Scan(&row.ID, &row.Name, &row.Enabled, &row.LastStatus, &row.OwnerID); err != nil {
			t.Fatal(err)
		}
		got[row.Name] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestMonitorStateSequence replays mixed writes and checks every physical row after each step.
func TestMonitorStateSequence(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		runMonitorSequence(t, dialect, 105, 64)
	})
}

// runMonitorSequence shares the fixed regression trace with longer seeded runs.
func runMonitorSequence(t *testing.T, dialect orm.Dialect, seed uint64, steps int) {
	rng := rand.New(rand.NewPCG(seed, 1))
	ctx := t.Context()
	pool := poolFor(t, dialect)
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	q := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()
	want := make(map[string]dashboard.Monitor)
	rollback := errors.New("cancel update")
	for step := range steps {
		name := fmt.Sprintf("monitor-%d", rng.IntN(5))
		row, exists := want[name]
		op := "insert"
		var err error
		if !exists {
			row = dashboard.Monitor{Name: name, LastStatus: "new"}
			err = q.Insert(ctx, &row)
			if row.ID == 0 && err == nil {
				t.Fatalf("seed %d step %d missing generated key", seed, step)
			}
			want[name] = row
		} else {
			switch rng.IntN(6) {
			case 0:
				op = "save"
				row.Enabled = !row.Enabled
				row.LastStatus = ""
				want[name] = row
				err = q.Save(ctx, &row)
			case 1:
				op = "set owner"
				owner := int64(rng.IntN(3))
				row.OwnerID = &owner
				want[name] = row
				err = q.UpdateOne(ctx, row.ID, m.OwnerID.Set(owner))
			case 2:
				op = "clear owner"
				row.OwnerID = nil
				want[name] = row
				err = q.UpdateOne(ctx, row.ID, m.OwnerID.SetNull())
			case 3:
				op = "rollback"
				err = db.Transaction(ctx, func(tx orm.DB) error {
					if err := tx.Query[dashboard.Monitor]().DeleteRecord(ctx, &row); err != nil {
						return err
					}
					return rollback
				})
				if !errors.Is(err, rollback) {
					t.Fatalf("seed %d step %d expected rollback, got %v", seed, step, err)
				}
				err = nil
			case 4:
				op = "upsert enabled"
				row.Enabled = !row.Enabled
				want[name] = row
				err = q.OnConflict(m.Name).Replace(m.Enabled).Upsert(ctx, []dashboard.Monitor{{Name: name, Enabled: row.Enabled, LastStatus: "ignored"}})
			case 5:
				op = "delete"
				delete(want, name)
				err = q.DeleteRecord(ctx, &row)
			}
		}
		if err != nil {
			t.Fatalf("seed %d step %d %s %s: %v", seed, step, op, name, err)
		}
		if got := storedMonitors(t, pool); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d step %d %s %s: stored %+v, want %+v", seed, step, op, name, got, want)
		}
	}
}

// membershipPair keeps the physical composite key independent of model conversions.
type membershipPair struct{ owner, target string }

// storedMemberships reads the entire link table to catch writes to a neighboring owner.
func storedMemberships(t *testing.T, pool *sql.DB, table string) map[membershipPair]bool {
	t.Helper()
	rows, err := pool.QueryContext(t.Context(), "SELECT owner_id, target_id FROM "+table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := make(map[membershipPair]bool)
	for rows.Next() {
		var pair membershipPair
		if err := rows.Scan(&pair.owner, &pair.target); err != nil {
			t.Fatal(err)
		}
		got[pair] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestMembershipStateSequence gives each decoded key a valid physical neighbor.
// The reference set changes only after a successful commit.
func TestMembershipStateSequence(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		runMembershipSequence(t, dialect, 10501, 48)
	})
}

// runMembershipSequence shares the fixed regression trace with longer seeded runs.
func runMembershipSequence(t *testing.T, dialect orm.Dialect, seed uint64, steps int) {
	ctx := t.Context()
	pool := poolFor(t, dialect)
	// MariaDB 10.11.6 loses a deleted and reinserted key on rollback in temporary InnoDB tables, even with direct SQL.
	table := fmt.Sprintf("edges_%d", time.Now().UnixNano())
	if _, err := pool.ExecContext(ctx, "CREATE TABLE "+table+" (owner_id VARCHAR(64), target_id VARCHAR(64), PRIMARY KEY(owner_id,target_id))"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec("DROP TABLE " + table); err != nil {
			t.Error(err)
		}
	})
	for _, statement := range []string{
		"CREATE TEMPORARY TABLE endpoints(id VARCHAR(64) PRIMARY KEY)",
		"INSERT INTO endpoints VALUES ('stored-a'),('stored-stored-a'),('stored-b'),('stored-stored-b')",
		"INSERT INTO " + table + " VALUES ('stored-a','stored-b'),('stored-stored-a','stored-stored-b')",
	} {
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	type edge struct{ owner, target recordCode }
	nodes := orm.Model[codedOwner]{Name: "endpoints", Columns: []string{"id"},
		Bind: func(r *codedOwner, d []any) { d[0] = &r.ID }}
	cols := []string{"owner_id", "target_id"}
	edges := orm.Model[edge]{Name: table, Columns: cols, Keys: cols, InsertColumns: cols,
		Bind:   func(r *edge, d []any) { d[0], d[1] = &r.owner, &r.target },
		Values: func(r *edge, d []any) { d[0], d[1] = r.owner, r.target }}
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	links := func(session orm.DB, owner recordCode) orm.Pivot[recordCode] {
		return orm.Membership(session, &nodes, &edges, &nodes, owner, "owner_id", "target_id",
			func(r *edge) recordCode { return r.target }, func(a, b recordCode) edge { return edge{a, b} })
	}
	want := map[membershipPair]bool{{"stored-a", "stored-b"}: true, {"stored-stored-a", "stored-stored-b"}: true}
	rng := rand.New(rand.NewPCG(seed, 2))
	ids := []recordCode{"a", "stored-a", "b", "stored-b"}
	rollback := errors.New("cancel membership edit")
	for step := range steps {
		owner, target := ids[rng.IntN(2)], ids[rng.IntN(len(ids))]
		pair := membershipPair{"stored-" + string(owner), "stored-" + string(target)}
		pivot := links(db, owner)
		op := []string{"attach", "detach", "replace", "clear", "reject", "rollback"}[rng.IntN(6)]
		var err error
		switch op {
		case "attach":
			err = pivot.Attach(ctx, target, target)
			want[pair] = true
		case "detach":
			err = pivot.Detach(ctx, target)
			delete(want, pair)
		case "replace", "clear":
			if op == "clear" {
				err = pivot.Clear(ctx)
			} else {
				err = pivot.Replace(ctx, target, target)
			}
			for k := range want {
				if k.owner == pair.owner {
					delete(want, k)
				}
			}
			if op == "replace" {
				want[pair] = true
			}
		case "reject":
			err = pivot.Replace(ctx, target, "missing")
			if !errors.Is(err, orm.ErrScope) {
				t.Fatalf("seed %d step %d expected missing endpoint, got %v", seed, step, err)
			}
			err = nil
		case "rollback":
			err = db.Transaction(ctx, func(tx orm.DB) error {
				edit := links(tx, owner)
				if err := edit.Clear(ctx); err != nil {
					return err
				}
				if err := edit.Attach(ctx, target); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatalf("seed %d step %d expected rollback, got %v", seed, step, err)
			}
			err = nil
		}
		if err != nil {
			t.Fatalf("seed %d step %d %s %+v: %v", seed, step, op, pair, err)
		}
		if got := storedMemberships(t, pool, table); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d step %d %s %+v: stored %+v, want %+v", seed, step, op, pair, got, want)
		}
	}
}
