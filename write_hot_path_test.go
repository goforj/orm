package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"reflect"
	"testing"
)

// writeCaptureConn records bindings without adding database execution costs.
type writeCaptureConn struct {
	driver.Conn
	query string
	args  []driver.NamedValue
}

// Close permits the benchmark's pool to release its connection.
func (*writeCaptureConn) Close() error { return nil }

// ExecContext retains the latest statement for write ownership checks.
func (c *writeCaptureConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.query, c.args = query, args
	return driver.RowsAffected(1), nil
}

// BenchmarkWriteHotPath measures typed assignments and statement compilation.
func BenchmarkWriteHotPath(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b", "c"}}
	fields := Changes(
		BindColumn[int, int](&m, 1).Set(1),
		BindColumn[int, int](&m, 2).Set(2),
		BindColumn[int, int](&m, 3).Set(3),
	)
	single := BindColumn[int, int](&m, 1).Set(1)
	b.Run("single", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := assignments[int](single, 1); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("assignments", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _, err := assignments(fields, 1)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	b.Run("update", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			cols, args, err := assignments(fields, 1)
			if err == nil {
				err = changeTable(b.Context(), q, &Event{}, "items", "update", cols, args, borrowedBindings)
			}
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

// TestWriteAssignmentReuse keeps typed bindings and caller-owned argument capacity intact.
func TestWriteAssignmentReuse(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	fields := Changes(BindColumn[int, int](&m, 1).Set(2), BindColumn[int, int](&m, 2).Set(3))
	for range 2 {
		cols, args, err := assignments(fields, 1)
		if err == nil {
			err = changeTable(t.Context(), q, &Event{}, "items", "update", cols, args, borrowedBindings)
		}
		if err != nil {
			t.Fatal(err)
		}
		if conn.query != `UPDATE "items" SET "a"=$1,"b"=$2 WHERE "id" = $3` {
			t.Fatal(conn.query)
		}
		if len(conn.args) != 3 || conn.args[0].Value != int64(2) || conn.args[1].Value != int64(3) || conn.args[2].Value != int64(7) {
			t.Fatal(conn.args)
		}
	}
	values := []any{4, "spare"}
	if err := changeTable(t.Context(), q, &Event{}, "items", "update", []string{"a"}, values[:1], borrowedBindings); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(values, []any{4, "spare"}) {
		t.Fatal(values)
	}
}

// TestWriteAssignmentPointerRejects prevents internal borrowing from accepting custom pointer values.
func TestWriteAssignmentPointerRejects(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	field := BindColumn[int, int](&m, 1).Set(2)
	if err := changeTable(t.Context(), q, &Event{}, "items", "update", []string{"a"}, []any{&field}, borrowedBindings); err == nil {
		t.Fatal("accepted an unsupported assignment pointer")
	}
	if conn.query != "" {
		t.Fatal("unsupported value reached the driver")
	}
}

// TestSingleAssignmentReuse checks that binding one typed value never aliases the next update.
func TestSingleAssignmentReuse(t *testing.T) {
	model := Model[int]{Columns: []string{"id", "a"}}
	value := BindColumn[int, int](&model, 1).Set(0)
	cols, args, err := assignments[int](value, 1)
	if err != nil {
		t.Fatal(err)
	}
	cols[0], args[0] = "other", nil
	nextCols, nextArgs, err := assignments[int](value, 1)
	if err != nil || len(nextCols) != 1 || len(nextArgs) != 1 || nextCols[0] != "a" || nextArgs[0] != value {
		t.Fatal(nextCols, nextArgs, err)
	}
}

// TestWriteTableResolution ensures each mutation quotes its resolved table exactly once.
func TestWriteTableResolution(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id", "price"}}
	for _, dialect := range []Dialect{SQLite, Postgres, MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			conn := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			var calls int
			name := "order"
			db := Open(pool, Config{Dialect: dialect, Table: func(shard, table string) (string, error) {
				calls++
				if shard != "east" || table != "items" {
					t.Fatal(shard, table)
				}
				return name, nil
			}}).Shard("east")
			q := model.Query(db).Where("id = ?", 5)
			quote, first, second := `"`, "?", "?"
			if dialect == MySQL {
				quote = "`"
			}
			if dialect == Postgres {
				first, second = "$1", "$2"
			}
			table := quote + name + quote
			where := " WHERE " + quote + "id" + quote + " = "
			want := "UPDATE " + table + " SET " + quote + "price" + quote + "=" + first + where + second
			if _, err := q.Update(t.Context(), BindColumn[int, int](&model, 1).Set(7)); err != nil || conn.query != want || calls != 1 {
				t.Fatal(conn.query, calls, err)
			}
			if _, err := q.Delete(t.Context()); err != nil || conn.query != "DELETE FROM "+table+where+first || calls != 2 {
				t.Fatal(conn.query, calls, err)
			}
			name, conn.query = "invalid.name", ""
			if _, err := q.Delete(t.Context()); err == nil || conn.query != "" || calls != 3 {
				t.Fatal(conn.query, calls, err)
			}
		})
	}
}
