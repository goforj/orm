package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestPostgresBooleanMixedConnections keeps one predicate valid across distinct session codecs.
func TestPostgresBooleanMixedConnections(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires disposable server")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	var serial atomic.Int32
	pool := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(_ context.Context, conn *pgx.Conn) error {
		if serial.Add(1) == 2 {
			conn.TypeMap().RegisterType(&pgtype.Type{Name: "bool", OID: pgtype.BoolOID, Codec: flagCodec{}})
		}
		return nil
	}))
	defer pool.Close()
	pool.SetMaxOpenConns(2)
	pool.SetMaxIdleConns(2)
	ctx := t.Context()
	var held [2]*sql.Conn
	defer func() {
		for _, conn := range held {
			if conn != nil {
				conn.Close()
			}
		}
	}()
	var pids [2]int
	for i := range held {
		held[i], err = pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := held[i].ExecContext(ctx, "CREATE TEMP TABLE monitors(id BIGINT PRIMARY KEY, enabled BOOLEAN); INSERT INTO monitors VALUES (1,TRUE),(2,FALSE),(3,FALSE),(4,NULL)"); err != nil {
			t.Fatal(err)
		}
		if err := held[i].QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pids[i]); err != nil {
			t.Fatal(err)
		}
	}
	if pids[0] == pids[1] {
		t.Fatal("expected distinct PostgreSQL sessions")
	}
	base := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
	yes := base.Filter(dashboard.Monitors().Enabled.Eq(true))
	no := base.Filter(dashboard.Monitors().Enabled.Eq(false))
	for step := range 8 {
		i := step % 2
		if err := held[i].Close(); err != nil {
			t.Fatal(err)
		}
		held[i] = nil
		if got, err := yes.Count(ctx); err != nil || got != int64(i+1) {
			t.Fatalf("session %d Eq(true) matched %d rows, want %d, err %v", i, got, i+1, err)
		}
		if got, err := no.Count(ctx); err != nil || got != int64(2-i) {
			t.Fatalf("session %d Eq(false) matched %d rows, want %d, err %v", i, got, 2-i, err)
		}
		held[i], err = pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var pid int
		if err := held[i].QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil || pid != pids[i] {
			t.Fatalf("session changed: got PID %d, want %d, err %v", pid, pids[i], err)
		}
	}
}

// TestPostgresBooleanCodecChanges checks warmed predicates after live codec replacement.
func TestPostgresBooleanCodecChanges(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	ctx := t.Context()
	if _, err := pool.ExecContext(ctx, "INSERT INTO monitors(id,name,enabled) VALUES (1,'a',TRUE),(2,'b',FALSE),(3,'c',FALSE)"); err != nil {
		t.Fatal(err)
	}
	base := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
	yes := base.Filter(dashboard.Monitors().Enabled.Eq(true))
	no := base.Filter(dashboard.Monitors().Enabled.Eq(false))
	for _, step := range []struct {
		codec pgtype.Codec
		yes   int64
	}{{pgtype.BoolCodec{}, 1}, {flagCodec{}, 2}, {pgtype.BoolCodec{}, 1}, {flagCodec{}, 2}} {
		conn, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = conn.Raw(func(driverConn any) error {
			driverConn.(*stdlib.Conn).Conn().TypeMap().RegisterType(&pgtype.Type{Name: "bool", OID: pgtype.BoolOID, Codec: step.codec})
			return nil
		})
		closeErr := conn.Close()
		if err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		for range 3 {
			if got, err := yes.Count(ctx); err != nil || got != step.yes {
				t.Fatalf("codec %T Eq(true) matched %d rows, want %d, err %v", step.codec, got, step.yes, err)
			}
			if got, err := no.Count(ctx); err != nil || got != 3-step.yes {
				t.Fatalf("codec %T Eq(false) matched %d rows, want %d, err %v", step.codec, got, 3-step.yes, err)
			}
		}
	}
}

// TestPostgresBooleanEnumMigration checks hot predicates after a column changes its parameter type.
func TestPostgresBooleanEnumMigration(t *testing.T) {
	for _, clear := range []bool{false, true} {
		name := "cached"
		if clear {
			name = "deallocated"
		}
		t.Run(name, func(t *testing.T) {
			pool := poolFor(t, orm.Postgres)
			ctx := t.Context()
			if _, err := pool.ExecContext(ctx, "INSERT INTO monitors(id,name,enabled) VALUES (1,'a',TRUE),(2,'b',FALSE),(3,'c',FALSE)"); err != nil {
				t.Fatal(err)
			}
			base := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
			yes := base.Filter(dashboard.Monitors().Enabled.Eq(true))
			no := base.Filter(dashboard.Monitors().Enabled.Eq(false))
			for range 3 {
				if got, err := yes.Count(ctx); err != nil || got != 1 {
					t.Fatalf("before migration Eq(true) matched %d rows, want 1, err %v", got, err)
				}
				if got, err := no.Count(ctx); err != nil || got != 2 {
					t.Fatalf("before migration Eq(false) matched %d rows, want 2, err %v", got, err)
				}
			}
			if _, err := pool.ExecContext(ctx, "CREATE TYPE pg_temp.flag_state AS ENUM ('t','f'); ALTER TABLE monitors ALTER COLUMN enabled TYPE pg_temp.flag_state USING (CASE WHEN enabled THEN 't' ELSE 'f' END)::pg_temp.flag_state"); err != nil {
				t.Fatal(err)
			}
			if clear {
				conn, err := pool.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				err = conn.Raw(func(driverConn any) error {
					return driverConn.(*stdlib.Conn).Conn().DeallocateAll(ctx)
				})
				closeErr := conn.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
			}
			for attempt := range 4 {
				got, err := yes.Count(ctx)
				if !clear && attempt == 0 && err != nil {
					var pgErr *pgconn.PgError
					if !errors.As(err, &pgErr) || (pgErr.Code != "42883" && pgErr.Code != "0A000") {
						t.Fatalf("unexpected initial migration error: %v", err)
					}
					t.Logf("initial cached plan rejected after migration: %v", err)
					continue
				}
				if err != nil || got != 1 {
					t.Fatalf("after migration attempt %d Eq(true) matched %d rows, want 1, err %v", attempt+1, got, err)
				}
				if got, err := no.Count(ctx); err != nil || got != 2 {
					t.Fatalf("after migration attempt %d Eq(false) matched %d rows, want 2, err %v", attempt+1, got, err)
				}
			}
		})
	}
}
