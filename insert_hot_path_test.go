package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
	"time"
)

// insertReuseConn preserves generated IDs and bindings across direct and prepared inserts.
type insertReuseConn struct {
	cacheConn
	statement             string
	value                 driver.Value
	next                  int64
	failPrepare, failExec bool
}

// Prepare distinguishes preparation failures from attempted writes.
func (c *insertReuseConn) Prepare(string) (driver.Stmt, error) {
	c.prepares++
	if c.failPrepare {
		return nil, errors.New("cannot prepare insert")
	}
	return &insertReuseStmt{cacheStmt{conn: &c.cacheConn}, c}, nil
}

// ExecContext records direct inserts so a failed prepared write cannot hide a replay.
func (c *insertReuseConn) ExecContext(_ context.Context, statement string, args []driver.NamedValue) (driver.Result, error) {
	c.direct++
	c.statement = statement
	c.value = args[0].Value
	c.next++
	return insertReuseResult(c.next), nil
}

// TestInsertTableResolution keeps dynamic routes and invalid identifiers out of cached SQL.
func TestInsertTableResolution(t *testing.T) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	var name string
	calls := 0
	db := Open(pool, Config{Dialect: MySQL, Table: func(shard, table string) (string, error) {
		calls++
		if shard != "east" || table != "items" {
			t.Fatal(shard, table)
		}
		return name, nil
	}}).Shard("east").WithoutAutomaticStatementReuse()
	m := insertReuseModel()
	start := m.PrepareQuery[int64, insertPlanQuery](nil)
	for i, table := range []string{"order", "order", "other", "order"} {
		name = table
		row := insertReuseRow{Value: table}
		if err := start(db).Insert(t.Context(), &row); err != nil || row.ID != int64(i+1) {
			t.Fatal(row, err)
		}
		want := "INSERT INTO `" + table + "` (`value`) VALUES (?)"
		if calls != i+1 || conn.statement != want {
			t.Fatal(calls, conn.statement)
		}
	}
	name = "not valid"
	row := insertReuseRow{Value: "reject"}
	if err := start(db).Insert(t.Context(), &row); err == nil || row.ID != 0 || conn.direct != 4 || calls != 5 {
		t.Fatal(row, err, calls, conn.direct)
	}
}

// insertReuseStmt returns a fresh generated ID for each execution of one SQL shape.
type insertReuseStmt struct {
	cacheStmt
	owner *insertReuseConn
}

// Exec exposes binding changes and ambiguous failures through the public Insert API.
func (s *insertReuseStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.owner.executions++
	if s.owner.failExec {
		return nil, io.ErrUnexpectedEOF
	}
	s.owner.value = args[0]
	s.owner.next++
	return insertReuseResult(s.owner.next), nil
}

// insertReuseResult models the generated key returned by MySQL.
type insertReuseResult int64

// LastInsertId returns the key of this execution rather than an earlier cached write.
func (r insertReuseResult) LastInsertId() (int64, error) { return int64(r), nil }

// RowsAffected lets Insert reject a missing row before publishing its generated key.
func (insertReuseResult) RowsAffected() (int64, error) { return 1, nil }

// insertReuseRow keeps the test mapping independent of generated constructor caches.
type insertReuseRow struct {
	ID    int64
	Value string
}

// insertReuseModel provides the same generated-key contract as a generated model.
func insertReuseModel() Model[insertReuseRow] {
	return Model[insertReuseRow]{
		Name: "items", Columns: []string{"id", "value"},
		ID:     func(row *insertReuseRow) *int64 { return &row.ID },
		Values: func(row *insertReuseRow, args []any) { args[0] = row.Value },
	}
}

// TestAutomaticInserts verifies reuse, fresh bindings, generated IDs and session opt-out.
func TestAutomaticInserts(t *testing.T) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	model := insertReuseModel()
	for i, session := range []DB{db, db, db, db.WithoutAutomaticStatementReuse()} {
		row := insertReuseRow{Value: []string{"first", "second", "third", "direct"}[i]}
		if err := model.Query(session).Insert(t.Context(), &row); err != nil || row.ID != int64(i+1) || conn.value != row.Value {
			t.Fatal(row, conn.value, err)
		}
	}
	if conn.direct != 2 || conn.prepares != 1 || conn.executions != 2 {
		t.Fatal(conn)
	}
}

// TestAutomaticInsertFailures preserves direct fallback and never replays an attempted insert.
func TestAutomaticInsertFailures(t *testing.T) {
	for _, prepareFailure := range []bool{false, true} {
		t.Run(map[bool]string{false: "execution", true: "preparation"}[prepareFailure], func(t *testing.T) {
			conn := &insertReuseConn{failPrepare: prepareFailure}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			defer mysqlStatements.expire(time.Now().Add(time.Hour))
			model := insertReuseModel()
			query := model.Query(Open(pool, Config{Dialect: MySQL}))
			first := insertReuseRow{Value: "first"}
			if err := query.Insert(t.Context(), &first); err != nil || first.ID != 1 {
				t.Fatal(first, err)
			}
			conn.failExec = true
			row := insertReuseRow{Value: "second"}
			err := query.Insert(t.Context(), &row)
			if prepareFailure {
				if err != nil || row.ID != 2 || conn.direct != 2 || conn.executions != 0 {
					t.Fatal(row, conn, err)
				}
			} else if !errors.Is(err, io.ErrUnexpectedEOF) || row.ID != 0 || row.Value != "second" || conn.direct != 1 || conn.executions != 1 || conn.closes != 1 {
				t.Fatal(row, conn, err)
			}
			if conn.prepares != 1 {
				t.Fatal(conn)
			}
		})
	}
}
