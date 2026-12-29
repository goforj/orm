package integration_test

import (
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/internal/pgcount"
)

// countWriter fails one outgoing request before PostgreSQL receives any bytes.
type countWriter struct {
	io.Writer
	armed     *atomic.Bool
	closeOnly bool
}

// Write recognizes a PostgreSQL Close message for a statement by its message
// type and the object type after the four-byte message length.
func (s *countWriter) Write(buf []byte) (int, error) {
	if len(buf) > 5 && (!s.closeOnly || buf[0] == 'C' && buf[5] == 'S') && s.armed.CompareAndSwap(true, false) {
		return 0, errors.New("injected write failure")
	}
	return s.Writer.Write(buf)
}

// TestPostgresBooleanFailure checks real driver recovery using disposable local connections.
func TestPostgresBooleanFailure(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires disposable server")
	}
	for _, mode := range []string{"closed", "write", "deallocate"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg, err := pgx.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			var armed atomic.Bool
			var connected atomic.Int64
			cfg.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
				return pgproto3.NewFrontend(r, &countWriter{Writer: w, armed: &armed, closeOnly: mode == "deallocate"})
			}
			pool := stdlib.OpenDB(*cfg,
				stdlib.OptionShouldPing(func(context.Context, stdlib.ShouldPingParams) bool { return false }),
				stdlib.OptionResetSession(func(ctx context.Context, conn *pgx.Conn) error {
					if mode == "closed" && armed.CompareAndSwap(true, false) {
						return conn.Close(ctx)
					}
					return nil
				}),
				stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
					connected.Add(1)
					sql := "CREATE TEMP TABLE monitors(enabled BOOLEAN); INSERT INTO monitors VALUES (true),(false),(false)"
					if mode == "deallocate" {
						sql = "CREATE TYPE pg_temp.flag AS ENUM ('t','f'); CREATE TEMP TABLE monitors(enabled pg_temp.flag); INSERT INTO monitors VALUES ('t'),('f'),('f')"
					}
					_, err := conn.Exec(ctx, sql)
					return err
				}),
			)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			if err := pool.PingContext(ctx); err != nil {
				t.Fatal(err)
			}
			q := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
			if mode != "deallocate" {
				// Warm both the parameter and literal so the next write executes the count.
				for range 2 {
					if n, err := q.Count(ctx); err != nil || n != 1 {
						t.Fatal(n, err)
					}
				}
			}
			armed.Store(true)
			n, err := q.Count(ctx)
			if armed.Load() || connected.Load() != 2 || n != 1 || err != nil {
				t.Fatalf("fault injected = %t, connections = %d, count = %d, err = %v", !armed.Load(), connected.Load(), n, err)
			}
			if result, err := q.Count(ctx); err != nil || result != 1 {
				t.Fatalf("recovery = %d, %v", result, err)
			}
			if pool.Stats().InUse != 0 {
				t.Fatal("connection leaked")
			}
		})
	}
}

// TestPostgresBooleanAdmission verifies the fallback for a SQL shape a future compiler might produce.
func TestPostgresBooleanAdmission(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	ctx := t.Context()
	call := pgcount.Registered.Load().Count
	if _, err := pool.ExecContext(ctx, "INSERT INTO monitors(id,name,enabled) VALUES (1,'one',TRUE),(2,'two',FALSE)"); err != nil {
		t.Fatal(err)
	}
	if n, err := call(ctx, pool, "SELECT COUNT(*) FROM monitors WHERE enabled IS NOT DISTINCT FROM $1", true); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	const text = "SELECT COUNT(*) FROM pg_temp.future_table WHERE enabled = $1"
	var e *pgconn.PgError
	if n, err := call(ctx, pool, text, true); n != 0 || !errors.As(err, &e) || e.Code != "42P01" {
		t.Fatal(n, err)
	}
	if _, err := pool.ExecContext(ctx, "CREATE TEMP TABLE future_table AS TABLE monitors"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if n, err := call(ctx, pool, text, true); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}
