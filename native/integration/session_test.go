package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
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

// TestPoolPrepared keeps identical SQL on the resolved endpoint even during concurrent use.
func TestPoolPrepared(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			writer, reader := poolFor(t, dialect), poolFor(t, dialect)
			for pool, name := range map[*sql.DB]string{writer: "live", reader: "stale"} {
				row := dashboard.Monitor{Name: name}
				if err := row.Query(native.Open(pool, native.Config{Dialect: dialect})).Insert(ctx, &row); err != nil {
					t.Fatal(err)
				}
			}
			db := native.Open(nil, native.Config{Dialect: dialect, Resolve: native.Replicas(writer, reader)})
			var saved native.DB
			err := db.Prepared(4, func(session native.DB) error {
				saved = session
				m := dashboard.Monitor{}
				var wg sync.WaitGroup
				for i := range 8 {
					wg.Go(func() {
						d, want := session, "stale"
						if i%2 == 0 {
							d, want = d.Primary(), "live"
						}
						for range 10 {
							row, err := m.Query(d).ByID(ctx, 1)
							if err != nil || row.Name != want {
								t.Error(want, row, err)
								return
							}
						}
					})
				}
				wg.Wait()
				q := m.Query(session)
				if err := q.UpdateOne(ctx, 1, dashboard.Status{LastStatus: "committed"}); err != nil {
					return err
				}
				rollback := errors.New("rollback")
				err := session.Transaction(ctx, func(tx native.DB) error {
					if err := m.Query(tx).UpdateOne(ctx, 1, dashboard.Status{LastStatus: "discard"}); err != nil {
						return err
					}
					row, err := m.Query(tx).ByID(ctx, 1)
					if err != nil || row.LastStatus != "discard" {
						t.Fatal(row, err)
					}
					return rollback
				})
				if !errors.Is(err, rollback) {
					t.Fatal(err)
				}
				row, err := m.Query(session.Primary()).ByID(ctx, 1)
				if err != nil || row.LastStatus != "committed" {
					t.Fatal(row, err)
				}
				if n, err := q.Count(ctx); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := (dashboard.Monitor{}).Query(saved).ByID(ctx, 1); !errors.Is(err, sql.ErrTxDone) {
				t.Fatal(err)
			}
			if reader.Stats().InUse != 0 || writer.Stats().InUse != 0 {
				t.Fatal("connection leaked")
			}
		})
	}
}

// TestPreparedWait releases the cache lock while a new statement waits on an occupied pool.
func TestPreparedWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	busy, free := poolFor(t, native.SQLite), poolFor(t, native.SQLite)
	db := native.Open(nil, native.Config{Dialect: native.SQLite, Resolve: native.Replicas(free, busy)})
	conn, err := busy.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	done := make(chan error, 1)
	err = db.Prepared(2, func(session native.DB) error {
		go func() { _, err := (dashboard.Monitor{}).Query(session).Count(ctx); done <- err }()
		for busy.Stats().WaitCount == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			time.Sleep(time.Millisecond)
		}
		_, err := (dashboard.Monitor{}).Query(session.Primary()).Count(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, sql.ErrTxDone) {
		t.Fatal(err)
	}
}

// TestPrepareFailure returns the reservation to the cache when the pool wait times out.
func TestPrepareFailure(t *testing.T) {
	pool := poolFor(t, native.SQLite)
	db := native.Open(pool, native.Config{Dialect: native.SQLite})
	ctx := t.Context()
	if err := db.Prepared(1, func(session native.DB) error {
		conn, err := pool.Conn(ctx)
		if err != nil {
			return err
		}
		q := dashboard.Monitor{}.Query(session)
		wait, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err = q.Count(wait)
		if e := conn.Close(); e != nil {
			return e
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		_, err = q.Count(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
