package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestPreparedLifetime exercises reuse, overflow, cancellation, isolation and scope expiry.
func TestPreparedLifetime(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.MySQL, orm.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			if err := db.Prepared(1, nil); err == nil {
				t.Fatal("root scope")
			}
			err := db.TransactionWith(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(tx orm.DB) error {
				if err := tx.TransactionWith(ctx, &sql.TxOptions{}, nil); err == nil {
					t.Fatal("nested isolation change")
				}
				if err := tx.Prepared(0, nil); err == nil {
					t.Fatal("invalid budget")
				}
				var retained orm.DB
				err := tx.Prepared(3, func(session orm.DB) error {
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
			err = db.TransactionWith(ctx, &sql.TxOptions{ReadOnly: true}, func(tx orm.DB) error {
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
	writer := poolFor(t, orm.Postgres)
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
	db := orm.Open(nil, orm.Config{Dialect: orm.Postgres, Resolve: orm.Replicas(writer, reader, writer)})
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
	if err := db.Transaction(ctx, func(tx orm.DB) error {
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
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('example',true,'up')"); err != nil {
				t.Fatal(err)
			}
			for _, hooks := range []orm.Hooks{{}, {Before: func(context.Context, orm.DB, orm.Event) error { return nil }}, {After: func(context.Context, orm.DB, orm.Event) error { return nil }}} {
				db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: hooks})
				m := dashboard.Monitor{}
				if _, err := m.Query(db).ForUpdate().First(ctx); err == nil {
					t.Fatal("accepted lock without caller transaction")
				}
				if err := m.Query(db).ForUpdate().Each(ctx, func(dashboard.Monitor) error { return nil }); err == nil {
					t.Fatal("accepted streaming lock without caller transaction")
				}
				if dialect != orm.SQLite {
					if err := db.Transaction(ctx, func(tx orm.DB) error { _, err := m.Query(tx).ForUpdate().First(ctx); return err }); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// TestPoolPrepared keeps identical SQL on the resolved endpoint even during concurrent use.
func TestPoolPrepared(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			writer, reader := poolFor(t, dialect), poolFor(t, dialect)
			for pool, name := range map[*sql.DB]string{writer: "live", reader: "stale"} {
				row := dashboard.Monitor{Name: name}
				if err := row.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Insert(ctx, &row); err != nil {
					t.Fatal(err)
				}
			}
			db := orm.Open(nil, orm.Config{Dialect: dialect, Resolve: orm.Replicas(writer, reader)})
			var saved orm.DB
			err := db.Prepared(4, func(session orm.DB) error {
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
				err := session.Transaction(ctx, func(tx orm.DB) error {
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
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		busy, free := poolFor(t, dialect), poolFor(t, dialect)
		db := orm.Open(nil, orm.Config{Dialect: dialect, Resolve: orm.Replicas(free, busy)})
		conn, err := busy.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		done := make(chan error, 1)
		err = db.Prepared(2, func(session orm.DB) error {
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
	})
}

// TestPrepareFailure returns the reservation to the cache when the pool wait times out.
func TestPrepareFailure(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		ctx := t.Context()
		if err := db.Prepared(1, func(session orm.DB) error {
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
	})
}

// TestMissingCallbacks rejects incomplete operations before routing or opening a transaction.
func TestMissingCallbacks(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(nil, orm.Config{Dialect: orm.SQLite, Resolve: func(context.Context, orm.Route) (*sql.DB, error) {
		t.Fatal("invalid callback reached resolver")
		return nil, nil
	}})
	q := dashboard.Monitor{}.Query(db)
	_, projection := orm.Project[int64](ctx, q, []string{"id"}, nil)
	for _, err := range []error{db.Transaction(ctx, nil), q.Each(ctx, nil), q.Batches(ctx, 1, nil), projection} {
		if err == nil {
			t.Fatal("accepted missing callback")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := q.Each(cancelled, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// TestStatementCacheLifetime checks shared application sessions across transaction boundaries.
func TestStatementCacheLifetime(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		cached, closeCache := db.WithStatementCache(8)
		defer closeCache()
		m := dashboard.Monitor{Name: "live"}
		if err := m.Query(cached).Insert(ctx, &m); err != nil {
			t.Fatal(err)
		}
		q := m.Query(cached.Primary())
		if _, err := q.ByID(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		discard := errors.New("discard")
		err := cached.Transaction(ctx, func(tx orm.DB) error {
			if err := m.Query(tx).UpdateOne(ctx, m.ID, dashboard.Status{LastStatus: "trial"}); err != nil {
				return err
			}
			return tx.Prepared(1, func(local orm.DB) error {
				got, err := m.Query(local).ByID(ctx, m.ID)
				if err != nil {
					return err
				}
				if got.LastStatus != "trial" {
					return errors.New("transaction read missed its write")
				}
				return discard
			})
		})
		if !errors.Is(err, discard) {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				got, err := q.ByID(ctx, m.ID)
				if err != nil || got.LastStatus != "" {
					t.Error(got, err)
				}
			})
		}
		wg.Wait()
		if err := closeCache(); err != nil {
			t.Fatal(err)
		}
		if _, err := q.ByID(ctx, m.ID); !errors.Is(err, sql.ErrTxDone) {
			t.Fatal(err)
		}
		if err := cached.Prepared(1, func(orm.DB) error { return nil }); !errors.Is(err, sql.ErrTxDone) {
			t.Fatal(err)
		}
		if n, err := m.Query(db).Count(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	})
}
