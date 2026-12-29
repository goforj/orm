package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// flagConnector advertises the original pgx driver while adapting a legacy flag.
type flagConnector struct{ driver.Connector }

// Connect keeps the normal pgx implementation for all operations except parameter conversion.
func (c flagConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return flagConn{conn.(*stdlib.Conn)}, nil
}

// flagConn stores enabled as the inverse of the application value.
type flagConn struct{ *stdlib.Conn }

// CheckNamedValue makes a skipped binding observable in the affected row IDs.
func (c flagConn) CheckNamedValue(v *driver.NamedValue) error {
	if flag, ok := v.Value.(bool); ok {
		v.Value = !flag
	}
	return c.Conn.CheckNamedValue(v)
}

// flagCodec implements the same storage convention on an unwrapped pgx connection.
type flagCodec struct{ pgtype.BoolCodec }

// PlanEncode preserves the format chosen by pgx for each parameter.
func (c flagCodec) PlanEncode(m *pgtype.Map, oid uint32, format int16, v any) pgtype.EncodePlan {
	plan := c.BoolCodec.PlanEncode(m, oid, format, v)
	if _, ok := v.(bool); ok && plan != nil {
		return flagPlan{plan}
	}
	return plan
}

// flagPlan changes the bit before the standard encoder produces the wire value.
type flagPlan struct{ pgtype.EncodePlan }

// Encode converts a native bool using the column's storage convention.
func (p flagPlan) Encode(value any, buf []byte) ([]byte, error) {
	return p.EncodePlan.Encode(!value.(bool), buf)
}

// TestPostgresBooleanConversion checks that pools reporting the same driver can
// apply different conversions when Eq selects rows for reads and writes.
func TestPostgresBooleanConversion(t *testing.T) {
	ordinary := poolFor(t, orm.Postgres)
	if _, err := ordinary.ExecContext(t.Context(), "INSERT INTO monitors(id,name,enabled) VALUES (1,'a',TRUE),(2,'b',FALSE),(3,'c',FALSE)"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(os.Getenv("ORM_POSTGRES_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	normal := orm.Open(ordinary, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
	enabled := dashboard.Monitors().Enabled
	yes, no := enabled.Eq(true), enabled.Eq(false)
	for _, name := range []string{"connector", "codec"} {
		t.Run(name, func(t *testing.T) {
			var pool *sql.DB
			if name == "connector" {
				pool = sql.OpenDB(flagConnector{stdlib.GetConnector(*cfg)})
			} else {
				pool = stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(_ context.Context, conn *pgx.Conn) error {
					conn.TypeMap().RegisterType(&pgtype.Type{Name: "bool", OID: pgtype.BoolOID, Codec: flagCodec{}})
					return nil
				}))
			}
			defer pool.Close()
			if pool.Driver() != ordinary.Driver() {
				t.Fatal("expected the same pgx driver for both pools")
			}
			pool.SetMaxOpenConns(1)
			ctx := t.Context()
			if _, err := pool.ExecContext(ctx, "CREATE TEMP TABLE monitors (id BIGINT PRIMARY KEY, enabled BOOLEAN); INSERT INTO monitors VALUES (1,TRUE),(2,FALSE),(3,FALSE),(4,NULL)"); err != nil {
				t.Fatal(err)
			}
			base := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
			q := base.Where("id > ?", int64(0))
			for range 2 {
				if got, err := normal.Filter(yes).Count(ctx); err != nil || got != 1 {
					t.Fatalf("ordinary Eq(true) matched %d rows, want 1, err %v", got, err)
				}
				if got, err := base.Filter(yes).Count(ctx); err != nil || got != 2 {
					t.Fatalf("single converted Eq(true) matched %d rows, want 2, err %v", got, err)
				}
				if got, err := base.Filter(no).Count(ctx); err != nil || got != 1 {
					t.Fatalf("single converted Eq(false) matched %d rows, want 1, err %v", got, err)
				}
				if got, err := q.Filter(yes).Count(ctx); err != nil || got != 2 {
					t.Fatalf("converted Eq(true) matched %d rows, want 2, err %v", got, err)
				}
				if got, err := q.Filter(no).Count(ctx); err != nil || got != 1 {
					t.Fatalf("converted Eq(false) matched %d rows, want 1, err %v", got, err)
				}
			}
			for _, step := range []struct {
				condition orm.Condition[dashboard.Monitor]
				deleted   int64
				left      string
			}{{yes, 2, "1,4"}, {no, 1, "4"}} {
				if n, err := q.Filter(step.condition).Delete(ctx); err != nil || n != step.deleted {
					t.Fatalf("deleted %d rows, want %d, err %v", n, step.deleted, err)
				}
				var remaining string
				if err := pool.QueryRowContext(ctx, "SELECT string_agg(id::text, ',' ORDER BY id) FROM monitors").Scan(&remaining); err != nil || remaining != step.left {
					t.Fatalf("remaining IDs %s, want %s, err %v", remaining, step.left, err)
				}
			}
		})
	}
}

// TestPostgresBooleanEnum checks that PostgreSQL can still infer an enum parameter
// from the column when a Go bool maps to the text labels t and f.
func TestPostgresBooleanEnum(t *testing.T) {
	pool := poolFor(t, orm.Postgres)
	ctx := t.Context()
	for _, sqlText := range []string{
		"CREATE TYPE pg_temp.flag_state AS ENUM ('t','f')",
		"ALTER TABLE monitors ALTER COLUMN enabled TYPE pg_temp.flag_state USING 'f'::pg_temp.flag_state",
		"INSERT INTO monitors(id,name,enabled) VALUES (1,'a','t'),(2,'b','f'),(3,'c','f')",
	} {
		if _, err := pool.ExecContext(ctx, sqlText); err != nil {
			t.Fatal(err)
		}
	}
	base := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[dashboard.Monitor]()
	q := base.Where("id > ?", int64(0))
	for _, flag := range []bool{true, false} {
		want := int64(2)
		if flag {
			want = 1
		}
		if got, err := base.Filter(dashboard.Monitors().Enabled.Eq(flag)).Count(ctx); err != nil || got != want {
			t.Fatalf("single enum Eq(%t) matched %d rows, want %d, err %v", flag, got, want, err)
		}
		if got, err := q.Filter(dashboard.Monitors().Enabled.Eq(flag)).Count(ctx); err != nil || got != want {
			t.Fatalf("Eq(%t) matched %d rows, want %d, err %v", flag, got, want, err)
		}
		if got, err := q.Where("enabled = ?", flag).Count(ctx); err != nil || got != want {
			t.Fatalf("Where with %t matched %d rows, want %d, err %v", flag, got, want, err)
		}
	}
}

// TestPostgresBooleanLiterals checks both statement shapes on one connection.
// A literal must not displace the policy binding or inline a value being stored.
func TestPostgresBooleanLiterals(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.Postgres)
	if _, err := pool.ExecContext(ctx, "INSERT INTO monitors(id,name,enabled,last_status,owner_id) VALUES (1,'one',TRUE,'up',1),(2,'two',FALSE,'down',1),(3,'three',TRUE,'up',2),(4,'four',FALSE,'down',2)"); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	base := orm.Open(pool, orm.Config{
		Dialect: orm.Postgres,
		Logger:  orm.NewConsoleLogger(&log),
		Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
			return []orm.Constraint{{Column: "owner_id", Value: int64(1)}}, nil
		},
	})
	m := dashboard.Monitors()
	db, closeCache := base.WithStatementCache(8)
	defer closeCache()
	for range 2 {
		for _, step := range []struct {
			bit bool
			sql string
			id  int64
		}{{true, "TRUE", 1}, {false, "FALSE", 2}} {
			condition := orm.EqBoolLiteral(m.Enabled, step.bit)
			q := db.Query[dashboard.Monitor]().Filter(m.ID.Gt(0), condition, m.ID.Lt(5))
			want := `"id" > $1 AND "enabled" = ` + step.sql + ` AND "id" < $2 AND "owner_id" = $3`
			if text, count, err := q.Inspect(ctx); err != nil || count != 3 || !strings.Contains(text, want) {
				t.Fatal(text, count, err)
			}
			if n, err := q.Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if row, err := q.First(ctx); err != nil || row.ID != step.id {
				t.Fatal(row, err)
			}
			if _, count, err := db.Query[dashboard.Monitor]().Filter(m.Enabled.Eq(step.bit)).Inspect(ctx); err != nil || count != 2 {
				t.Fatal("Eq lost its binding", count, err)
			}
		}
	}
	log.Reset()
	if err := db.Transaction(ctx, func(tx orm.DB) error {
		q := tx.Query[dashboard.Monitor]()
		if n, err := q.Filter(orm.EqBoolLiteral(m.Enabled, true)).Update(ctx, m.Enabled.Set(false)); err != nil || n != 1 {
			t.Fatalf("updated %d rows, want 1, err %v", n, err)
		}
		if n, err := q.Filter(orm.EqBoolLiteral(m.Enabled, false)).Delete(ctx); err != nil || n != 2 {
			t.Fatalf("deleted %d rows, want 2, err %v", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), `SET "enabled"=$1 WHERE "enabled" = TRUE AND "owner_id" = $2`) ||
		!strings.Contains(log.String(), `DELETE FROM "monitors" WHERE "enabled" = FALSE AND "owner_id" = $1`) {
		t.Fatal(log.String())
	}
	var remaining string
	if err := pool.QueryRowContext(ctx, "SELECT string_agg(id::text, ',' ORDER BY id) FROM monitors").Scan(&remaining); err != nil || remaining != "3,4" {
		t.Fatalf("remaining IDs %s, want 3,4, err %v", remaining, err)
	}
}
