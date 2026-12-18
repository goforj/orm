package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestStatementConsole checks the actual statements from a generated query and its child loader.
func TestStatementConsole(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		ctx := t.Context()
		var out bytes.Buffer
		logger := orm.NewConsoleLogger(&out)
		logger.SlowOnly = true
		logger.ShowCaller = true
		db := orm.Open(pool, orm.Config{Dialect: dialect, Logger: logger})
		logger.ShowArgs = true
		q := db.Query[dashboard.Monitor]()
		row := dashboard.Monitor{Name: "private-name", Enabled: true}
		if err := q.Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		if err := db.Query[dashboard.Check]().Insert(ctx, &dashboard.Check{MonitorID: row.ID, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
		if out.Len() != 0 {
			t.Fatal(out.String())
		}
		condition := dashboard.Monitors().ID.InQuery(db.Query[dashboard.Check](), dashboard.Checks().MonitorID)
		rows, err := q.Debug().Filter(condition, dashboard.Monitors().Name.Eq(row.Name)).WithChecks().All(ctx)
		if err != nil || len(rows) != 1 || len(rows[0].Checks) != 1 {
			t.Fatal(rows, err)
		}
		if _, err := q.Count(ctx); err != nil {
			t.Fatal(err)
		}
		got := out.String()
		t.Log(got)
		if strings.Count(got, "\n") != 2 || strings.Count(got, " · rows 1 #logger_test.go:") != 2 || strings.Contains(got, row.Name) || strings.Contains(got, "\033") || !strings.Contains(got, " · duration ") {
			t.Fatal(got)
		}
		out.Reset()
		if _, err := q.Debug().ByID(ctx, -1); !errors.Is(err, sql.ErrNoRows) || !strings.Contains(out.String(), " · rows 0") || strings.Contains(out.String(), "ERROR") {
			t.Fatal(err, out.String())
		}
		out.Reset()
		if err := q.Insert(ctx, &dashboard.Monitor{Name: row.Name}); err == nil || !strings.Contains(out.String(), "ERROR ") || strings.Contains(out.String(), row.Name) {
			t.Fatal(err, out.String())
		}
	})
}

// TestStatementJSON verifies level, argument visibility, and row counts across cached statements.
func TestStatementJSON(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	ctx := t.Context()
	var out bytes.Buffer
	logger := orm.NewLogger(slog.New(slog.NewJSONHandler(&out, nil)))
	logger.SlowThreshold = time.Nanosecond
	logger.ShowArgs = true
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: logger})
	err := db.Prepared(5, func(d orm.DB) error {
		q := d.Query[dashboard.Monitor]()
		if err := q.Insert(ctx, &dashboard.Monitor{Name: "edge"}); err != nil {
			return err
		}
		for range 2 {
			if _, err := q.Filter(dashboard.Monitors().Name.Eq("edge")).All(ctx); err != nil {
				return err
			}
		}
		_, err := q.WhereID(1).Delete(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatal(lines)
	}
	for i, line := range lines {
		var entry struct {
			Level, SQL string
			Rows       *int
			Args       []any
			Duration   int64
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.Level != "WARN" || entry.Rows == nil || *entry.Rows != 1 || entry.Duration <= 0 || !strings.Contains(entry.SQL, "?") || len(entry.Args) == 0 || i != 3 && entry.Args[0] != "edge" {
			t.Fatal(err, line)
		}
	}
}

// TestStatementRaw omits unknown row counts and keeps callback errors out of logs.
func TestStatementRaw(t *testing.T) {
	var out bytes.Buffer
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite, Logger: orm.NewConsoleLogger(&out)})
	failure := errors.New("private failure")
	err := db.Raw(t.Context(), "SELECT ?\n", func(*sql.Rows) error { return failure }, "private value")
	if err != failure || strings.Count(out.String(), "\n") != 1 || !strings.HasPrefix(out.String(), "ERROR SELECT ?") || strings.Contains(out.String(), "rows") || strings.Contains(out.String(), "private") {
		t.Fatal(err, out.String())
	}
}

// TestStatementRollback exercises the transaction executor and savepoint cleanup.
func TestStatementRollback(t *testing.T) {
	var out bytes.Buffer
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite, Logger: orm.NewConsoleLogger(&out)})
	ctx := t.Context()
	failure := errors.New("rollback")
	err := db.Transaction(ctx, func(d orm.DB) error {
		return d.Transaction(ctx, func(nested orm.DB) error {
			if _, err := nested.Query[dashboard.Monitor]().Count(ctx); err != nil {
				return err
			}
			return failure
		})
	})
	if err != failure || strings.Count(out.String(), "\n") != 4 || !strings.Contains(out.String(), "ROLLBACK TO SAVEPOINT") || !strings.Contains(out.String(), "RELEASE SAVEPOINT") {
		t.Fatal(err, out.String())
	}
}

// TestStatementStream records scan errors and early exits exactly once.
func TestStatementStream(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	var out bytes.Buffer
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: orm.NewConsoleLogger(&out)})
	if _, err := pool.Exec("INSERT INTO monitors(name,enabled,last_status) VALUES('edge',true,'up'),('other',true,'up')"); err != nil {
		t.Fatal(err)
	}
	q := db.Query[dashboard.Monitor]()
	if err := q.Each(t.Context(), func(dashboard.Monitor) error { return context.Canceled }); err != context.Canceled {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), " · rows 1") {
		t.Fatal(out.String())
	}
	out.Reset()
	if _, err := pool.Exec("UPDATE monitors SET enabled='invalid'"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.All(t.Context()); err == nil || !strings.HasPrefix(out.String(), "ERROR ") || strings.Count(out.String(), "\n") != 1 {
		t.Fatal(err, out.String())
	}
}

// TestStatementMySQLBatch checks the entire command because RowsAffected reports only the last insert.
func TestStatementMySQLBatch(t *testing.T) {
	pool, table := mysqlWriter(t, true, true)
	cfg := mysqlConfig(table)
	var out bytes.Buffer
	cfg.Logger = orm.NewConsoleLogger(&out)
	q := orm.Open(pool, cfg).Query[dashboard.Monitor]()
	if err := q.InsertMany(t.Context(), []dashboard.Monitor{{Name: "first"}, {Name: "second"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 1 || !strings.HasSuffix(out.String(), " · rows 2\n") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := q.InsertMany(t.Context(), []dashboard.Monitor{{Name: "third"}, {Name: "second"}}); err == nil || !strings.HasPrefix(out.String(), "ERROR INSERT") {
		t.Fatal(err, out.String())
	}
}

// TestStatementPrepareFailure covers the uncached prepare used for repeated MySQL inserts.
func TestStatementPrepareFailure(t *testing.T) {
	pool := poolFor(t, orm.MySQL)
	var out bytes.Buffer
	cfg := mysqlConfig("missing_log_test_table")
	cfg.Logger = orm.NewConsoleLogger(&out)
	cfg.Logger.SlowOnly = true
	q := orm.Open(pool, cfg).Query[dashboard.Monitor]()
	err := q.InsertMany(t.Context(), []dashboard.Monitor{{Name: "first"}, {Name: "second"}})
	if err == nil || !strings.HasPrefix(out.String(), "ERROR INSERT") || strings.Count(out.String(), "\n") != 1 {
		t.Fatal(err, out.String())
	}
}
