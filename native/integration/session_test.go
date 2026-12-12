package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
)

// TestPreparedLifetime exercises reuse, overflow, cancellation, isolation and scope expiry.
func TestPreparedLifetime(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.MySQL, native.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			pool := poolFor(t, dialect)
			db := native.Open(pool, native.Config{Dialect: dialect})
			if err := db.Prepared(1, nil); err == nil {
				t.Fatal("root scope")
			}
			err := db.TransactionWith(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(tx native.DB) error {
				if err := tx.TransactionWith(ctx, &sql.TxOptions{}, nil); err == nil {
					t.Fatal("nested isolation change")
				}
				if err := tx.Prepared(0, nil); err == nil {
					t.Fatal("invalid budget")
				}
				var retained native.DB
				err := tx.Prepared(3, func(session native.DB) error {
					retained = session
					if err := session.Prepared(1, nil); err == nil {
						t.Fatal("nested cache")
					}
					q := dashboard.Monitor{}.Query(session)
					for _, name := range []string{"one", "two"} {
						r := dashboard.Monitor{Name: name}
						if err := q.Insert(ctx, &r); err != nil {
							return err
						}
						if _, err := q.ByID(ctx, r.ID); err != nil {
							return err
						}
						if _, err := q.WhereID(r.ID).Update(ctx, dashboard.Status{LastStatus: name}); err != nil {
							return err
						}
						if _, err := q.Count(ctx); err != nil {
							return err
						}
					}
					stopped, stop := context.WithCancel(ctx)
					stop()
					if _, err := q.All(stopped); !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					return nil
				})
				if err != nil {
					return err
				}
				if _, err := (dashboard.Monitor{}).Query(retained).All(ctx); !errors.Is(err, sql.ErrTxDone) {
					t.Fatal(err)
				}
				wait, stop := context.WithTimeout(ctx, 10*time.Millisecond)
				defer stop()
				if _, err := (dashboard.Monitor{}).Query(db).All(wait); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if pool.Stats().InUse != 0 {
				t.Fatal("connection leaked")
			}
			err = db.TransactionWith(ctx, &sql.TxOptions{ReadOnly: true}, func(tx native.DB) error {
				if _, err := (dashboard.Monitor{}).Query(tx).Count(ctx); err != nil {
					return err
				}
				if err := (dashboard.Monitor{}).Query(tx).Insert(ctx, &dashboard.Monitor{Name: "blocked"}); err == nil {
					t.Fatal("read-only write")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestReplicaEndpoints uses independent PostgreSQL servers so lag and unavailable readers are deterministic.
func TestReplicaEndpoints(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_READER_DSN")
	if dsn == "" {
		t.Skip("requires two disposable servers")
	}
	ctx := t.Context()
	writer := poolFor(t, native.Postgres)
	reader, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	reader.SetMaxOpenConns(1)
	defer reader.Close()
	for _, text := range []string{"CREATE TEMPORARY TABLE monitors(id bigint,name text,enabled boolean,last_status text,owner_id bigint)", "CREATE TEMPORARY TABLE checks(id bigint,monitor_id bigint,status text)", "INSERT INTO monitors VALUES(1,'stale',true,'ok',NULL)", "INSERT INTO checks VALUES(1,1,'old')"} {
		if _, err := reader.Exec(text); err != nil {
			t.Fatal(err)
		}
	}
	db := native.Open(nil, native.Config{Dialect: native.Postgres, Resolve: native.Replicas(writer, reader, writer)})
	q := dashboard.Monitor{}.Query(db)
	row := dashboard.Monitor{Name: "current"}
	if err := q.Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stale", "current"} {
		got, err := q.WithChecks().ByID(ctx, row.ID)
		if err != nil || got.Name != name || (name == "stale") != (len(got.Checks) == 1) {
			t.Fatal(got, err)
		}
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.First(ctx); err == nil {
		t.Fatal("unavailable reader was silently retried")
	}
	if got, err := row.Query(db.Primary()).First(ctx); err != nil || got.Name != "current" {
		t.Fatal(got, err)
	}
	if err := db.Transaction(ctx, func(tx native.DB) error {
		got, err := row.Query(tx).WithChecks().First(ctx)
		if got.Name != "current" {
			t.Fatal(got)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestLockOwnership ensures operation callbacks cannot shorten the lock lifetime.
func TestLockOwnership(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('example',true,'up')"); err != nil {
				t.Fatal(err)
			}
			for _, hooks := range []native.Hooks{{}, {Before: func(context.Context, native.DB, native.Event) error { return nil }}, {After: func(context.Context, native.DB, native.Event) error { return nil }}} {
				db := native.Open(pool, native.Config{Dialect: dialect, Hooks: hooks})
				m := dashboard.Monitor{}
				if _, err := m.Query(db).ForUpdate().First(ctx); err == nil {
					t.Fatal("accepted lock without caller transaction")
				}
				if err := m.Query(db).ForUpdate().Each(ctx, func(dashboard.Monitor) error { return nil }); err == nil {
					t.Fatal("accepted streaming lock without caller transaction")
				}
				if dialect != native.SQLite {
					if err := db.Transaction(ctx, func(tx native.DB) error { _, err := m.Query(tx).ForUpdate().First(ctx); return err }); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}
