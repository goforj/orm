package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	_ "goforj.dev/orm/plugins/pgx"
)

// lastCount observes the server from another session so the inspection cannot mask an incorrect query.
func lastCount(t *testing.T, monitor *sql.DB, pid int, suffix string) {
	t.Helper()
	var query string
	if err := monitor.QueryRowContext(t.Context(), "SELECT query FROM pg_stat_activity WHERE pid=$1", pid).Scan(&query); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(query, `WHERE "enabled" = `+suffix) {
		t.Fatalf("expected comparison with %s, server received %s", suffix, query)
	}
}

// TestPostgresBooleanExecution distinguishes a faster count from a different SQL log or query API.
func TestPostgresBooleanExecution(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	monitor := poolFor(t, orm.Postgres)
	ctx := t.Context()
	var pid int
	if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, "INSERT INTO monitors(id,name,enabled) VALUES (1,'a',TRUE),(2,'b',FALSE),(3,'c',FALSE)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.Postgres})
	col := dashboard.Monitors().Enabled
	check := func(session orm.DB, flag bool, sqlValue string) {
		t.Helper()
		want := int64(2)
		if flag {
			want = 1
		}
		q := session.Query[dashboard.Monitor]().Filter(col.Eq(flag))
		if n, err := q.Count(ctx); n != want || err != nil {
			t.Fatal(n, err)
		}
		lastCount(t, monitor, pid, sqlValue)
		if text, n, err := q.Inspect(ctx); err != nil || n != 1 || !strings.HasSuffix(text, `"enabled" = $1`) {
			t.Fatal(text, n, err)
		}
	}
	check(db, true, "$1")
	check(db, false, "FALSE")
	check(db, true, "TRUE")
	check(db.WithoutAutomaticStatementReuse(), true, "$1")
	if err := db.Transaction(ctx, func(tx orm.DB) error { check(tx, false, "$1"); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := db.Prepared(2, func(cached orm.DB) error { check(cached, true, "$1"); return nil }); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	check(orm.Open(pool, orm.Config{Dialect: orm.Postgres, Logger: orm.NewConsoleLogger(&log)}), false, "$1")
	if !strings.Contains(log.String(), `"enabled" = $1`) {
		t.Fatal(log.String())
	}
	check(db, true, "TRUE")
}

// TestPostgresBooleanStatementNames keeps pgx from treating generated SQL as
// the name of a different statement that belongs to the caller.
func TestPostgresBooleanStatementNames(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	ctx := t.Context()
	const name = `SELECT COUNT(*) FROM "monitors" WHERE "enabled" = TRUE`
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(raw any) error {
		_, err := raw.(*stdlib.Conn).Conn().Prepare(ctx, name, "SELECT 99::bigint")
		return err
	})
	if closed := conn.Close(); err != nil || closed != nil {
		t.Fatal(err, closed)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.Postgres})
	q := db.Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
	for range 3 {
		if n, err := q.Count(ctx); err != nil || n != 0 {
			t.Fatalf("count on an empty table = %d, %v", n, err)
		}
	}
	var n int64
	if err := pool.QueryRowContext(ctx, name).Scan(&n); err != nil || n != 99 {
		t.Fatalf("caller's prepared statement = %d, %v", n, err)
	}
}

// TestPostgresBooleanReservedName checks that a statement installed by the
// application after admission survives a collision on either preparation.
func TestPostgresBooleanReservedName(t *testing.T) {
	for _, variant := range []string{"bound", "literal"} {
		t.Run(variant, func(t *testing.T) {
			pool := poolFor(t, orm.Postgres)
			ctx := t.Context()
			db := orm.Open(pool, orm.Config{Dialect: orm.Postgres})
			q := db.Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
			if n, err := q.Count(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			var name string
			if err := pool.QueryRowContext(ctx, "SELECT name FROM pg_prepared_statements WHERE name LIKE 'goforj_%'").Scan(&name); err != nil {
				t.Fatal(err)
			}
			conn, err := pool.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = conn.Raw(func(raw any) error {
				c := raw.(*stdlib.Conn).Conn()
				if variant == "literal" {
					name += "_t"
				} else if err := c.Deallocate(ctx, name); err != nil {
					return err
				}
				_, err := c.Prepare(ctx, name, "SELECT 42::bigint")
				return err
			})
			if closed := conn.Close(); err != nil || closed != nil {
				t.Fatal(err, closed)
			}
			for range 2 {
				if n, err := q.Count(ctx); err != nil || n != 0 {
					t.Fatal(n, err)
				}
			}
			var n int64
			if err := pool.QueryRowContext(ctx, name).Scan(&n); err != nil || n != 42 {
				t.Fatalf("colliding statement = %d, %v", n, err)
			}
		})
	}
}

// TestPostgresBooleanBudget ensures that many shard names cannot grow the private statement set.
func TestPostgresBooleanBudget(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	ctx := t.Context()
	if _, err := pool.ExecContext(ctx, "PREPARE goforj_boolean_probe AS SELECT 42; INSERT INTO monitors(id,name,enabled) VALUES (1,'a',TRUE)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.Postgres, Table: func(shard, logical string) (string, error) { return logical + shard, nil }})
	for i := range 10 {
		suffix := fmt.Sprint(i)
		if _, err := pool.ExecContext(ctx, "CREATE TEMP VIEW monitors"+suffix+" AS TABLE monitors"); err != nil {
			t.Fatal(err)
		}
		q := db.Shard(suffix).Query[dashboard.Monitor]()
		for _, flag := range []bool{true, true, false} {
			want := int64(0)
			if flag {
				want = 1
			}
			if n, err := q.Filter(dashboard.Monitors().Enabled.Eq(flag)).Count(ctx); err != nil || n != want {
				t.Fatal(i, flag, n, err)
			}
		}
	}
	var retained, untouched int
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM pg_prepared_statements WHERE name LIKE 'goforj_%' AND name <> 'goforj_boolean_probe'").Scan(&retained); err != nil || retained != 12 {
		t.Fatal(retained, err)
	}
	if err := pool.QueryRowContext(ctx, "EXECUTE goforj_boolean_probe").Scan(&untouched); err != nil || untouched != 42 {
		t.Fatal(untouched, err)
	}
}

// TestPostgresBooleanTransientFailure injects a server cancellation after the
// query starts. The sequence detects any second execution hidden by a retry.
func TestPostgresBooleanTransientFailure(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	monitor := poolFor(t, orm.Postgres)
	ctx := t.Context()
	_, err := pool.ExecContext(ctx, `
  CREATE TEMP SEQUENCE attempts;
  CREATE FUNCTION pg_temp.check_flag() RETURNS boolean LANGUAGE plpgsql VOLATILE AS $$
  BEGIN
    PERFORM nextval('attempts');
    IF current_setting('goforj.cancel', true) = 'on' THEN
      RAISE SQLSTATE '57014' USING MESSAGE = 'test cancellation';
    END IF;
    RETURN true;
  END $$;
  CREATE TEMP VIEW readings AS SELECT pg_temp.check_flag() AS enabled;`)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.Postgres, Table: func(string, string) (string, error) { return "readings", nil }})
	q := db.Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
	if n, err := q.Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := pool.ExecContext(ctx, "SET goforj.cancel='on'"); err != nil {
		t.Fatal(err)
	}
	var problem *pgconn.PgError
	if n, err := q.Count(ctx); n != 0 || !errors.As(err, &problem) || problem.Code != "57014" {
		t.Fatal(n, err)
	}
	if _, err := pool.ExecContext(ctx, "SET goforj.cancel='off'"); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	lastCount(t, monitor, pid, "TRUE")
	var calls int
	if err := pool.QueryRowContext(ctx, "SELECT last_value FROM attempts").Scan(&calls); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}

// TestPostgresBooleanProtocol leaves driver configuration and application metadata alone.
func TestPostgresBooleanProtocol(t *testing.T) {
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires disposable server")
	}
	for _, name := range []string{"describe", "small-cache", "tracer", "custom-data", "result-codec"} {
		t.Run(name, func(t *testing.T) {
			cfg, err := pgx.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "describe":
				cfg.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
			case "small-cache":
				cfg.StatementCacheCapacity = 2
			case "tracer":
				cfg.Tracer = multitracer.New()
			}
			pool := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(_ context.Context, c *pgx.Conn) error {
				switch name {
				case "custom-data":
					c.PgConn().CustomData()["goforj.dev/orm/plugins/pgx/boolean-count"] = "caller"
				case "result-codec":
					c.TypeMap().RegisterType(&pgtype.Type{Name: "int8", OID: pgtype.Int8OID, Codec: &pgtype.Int8Codec{}})
				}
				return nil
			}))
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			ctx := t.Context()
			if _, err := pool.ExecContext(ctx, "CREATE TEMP TABLE monitors(enabled BOOLEAN); INSERT INTO monitors VALUES (TRUE),(FALSE),(NULL)"); err != nil {
				t.Fatal(err)
			}
			var pid int
			if err := pool.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
				t.Fatal(err)
			}
			q := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
			for range 3 {
				if n, err := q.Count(ctx); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			lastCount(t, poolFor(t, orm.Postgres), pid, "$1")
		})
	}
}
