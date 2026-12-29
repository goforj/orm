package orm

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// assignedInsertModel exercises assigned keys through the existing generated query constructor.
func assignedInsertModel() Model[insertReuseRow] {
	m := insertReuseModel()
	m.ID = nil
	m.Keys = []string{"id"}
	m.InsertColumns = []string{"id", "value"}
	m.Bind = func(row *insertReuseRow, dest []any) { dest[0], dest[1] = &row.ID, &row.Value }
	m.Values = func(row *insertReuseRow, args []any) { args[0], args[1] = row.ID, row.Value }
	return m
}

// BenchmarkAssignedKeyInsert compares generated construction and handwritten model queries.
func BenchmarkAssignedKeyInsert(b *testing.B) {
	for _, planned := range []bool{false, true} {
		b.Run(fmt.Sprintf("planned%t", planned), func(b *testing.B) {
			conn := &insertReuseConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			m := assignedInsertModel()
			d := Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse()
			q := m.Query(d)
			if planned {
				q = m.PrepareQuery[int64, insertPlanQuery](nil)(d).Query
			}
			b.ReportAllocs()
			for b.Loop() {
				row := insertReuseRow{ID: 101, Value: "assigned"}
				if err := q.Insert(b.Context(), &row); err != nil || row.ID != 101 {
					b.Fatal(row, err)
				}
			}
		})
	}
}

// TestAssignedInsertOwnership preserves callback storage and validates changing SQL mappings.
func TestAssignedInsertOwnership(t *testing.T) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	m := assignedInsertModel()
	var saved [][]any
	var retained []*insertReuseRow
	m.Values = func(row *insertReuseRow, args []any) {
		if len(args) != len(m.InsertColumns) || cap(args) != len(args) {
			t.Fatalf("argument shape %d/%d", len(args), cap(args))
		}
		for i := range args {
			args[i] = row.Value
		}
		saved = append(saved, args)
		retained = append(retained, row)
	}
	name := "first"
	d := Open(pool, Config{Dialect: MySQL, Table: func(string, string) (string, error) { return name, nil }}).WithoutAutomaticStatementReuse()
	start := m.PrepareQuery[int64, insertPlanQuery](nil)
	for i := range 4 {
		if i == 1 {
			m.InsertColumns = []string{"id"}
		}
		if i == 2 {
			name = "second"
		}
		row := insertReuseRow{ID: 42, Value: fmt.Sprint(i)}
		if err := start(d).Insert(t.Context(), &row); err != nil || row.ID != 42 {
			t.Fatal(row, err)
		}
		if !strings.Contains(conn.statement, "`"+name+"`") {
			t.Fatal(conn.statement)
		}
		for j := range i {
			want := []any{fmt.Sprint(j)}
			if j == 0 {
				want = append(want, fmt.Sprint(j))
			}
			if !slices.Equal(saved[j], want) {
				t.Fatal(saved)
			}
			if retained[j] == retained[i] {
				t.Fatal("reused row")
			}
		}
	}
	if !slices.Equal(saved[0], []any{"0", "0"}) {
		t.Fatal(saved)
	}
	name = "invalid name"
	row := insertReuseRow{ID: 42}
	if err := start(d).Insert(t.Context(), &row); err == nil || conn.direct != 4 {
		t.Fatal(err, conn.direct)
	}
}

// TestAssignedInsertBindingWidth preserves shape changes made by an observable Bind callback.
func TestAssignedInsertBindingWidth(t *testing.T) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	m := assignedInsertModel()
	m.Columns = []string{"id", "value", "extra"}
	m.Bind = func(row *insertReuseRow, dest []any) {
		dest[0], dest[1], dest[2] = &row.ID, &row.Value, &row.Value
		m.InsertColumns = []string{"id", "value", "extra"}
	}
	var retained [][]any
	m.Values = func(row *insertReuseRow, args []any) {
		if len(args) != 3 || cap(args) != 3 {
			t.Fatalf("argument shape %d/%d", len(args), cap(args))
		}
		args[0], args[1], args[2] = row.ID, row.Value, "extra"
		retained = append(retained, args)
	}
	q := m.Query(Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse())
	for i := range 2 {
		row := insertReuseRow{ID: 42, Value: fmt.Sprint(i)}
		if err := q.Insert(t.Context(), &row); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(retained[0], []any{int64(42), "0", "extra"}) {
		t.Fatal(retained)
	}
}

// TestSingleBatchInsertPlan keeps generated keys private even when a batch shares SQL with Insert.
func TestSingleBatchInsertPlan(t *testing.T) {
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	table := "items"
	db := Open(pool, Config{Dialect: MySQL, Table: func(string, string) (string, error) { return table, nil }}).WithoutAutomaticStatementReuse()
	m := insertReuseModel()
	q := m.PrepareQuery[int64, insertPlanQuery](nil)(db).Query
	rows := []insertReuseRow{{Value: "first"}}
	for _, tc := range []struct {
		name, column, value, want string
	}{
		{"items", "value", "first", "INSERT INTO `items` (`value`) VALUES (?)"},
		{"items", "value", "next", "INSERT INTO `items` (`value`) VALUES (?)"},
		{"items", "label", "other", "INSERT INTO `items` (`label`) VALUES (?)"},
		{"archive", "value", "last", "INSERT INTO `archive` (`value`) VALUES (?)"},
		{"items", "", "", "INSERT INTO `items` () VALUES ()"},
	} {
		table, rows[0].Value = tc.name, tc.value
		m.InsertColumns = []string{tc.column}
		if tc.column == "" {
			m.InsertColumns = []string{}
			m.Values = func(*insertReuseRow, []any) {}
		}
		if err := q.InsertManyWithoutIDs(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
		if conn.query != tc.want || rows[0].ID != 0 || len(conn.args) != len(m.InsertColumns) {
			t.Fatal(conn.query, conn.args, rows)
		}
		if tc.column != "" && conn.args[0].Value != tc.value {
			t.Fatal(conn.args)
		}
	}
	if plan := q.plans.insert.Load(); plan == nil || plan.text != "INSERT INTO `items` (`value`) VALUES (?)" {
		t.Fatal(plan)
	}
}

// insertBatchProbe distinguishes committed writes from reads that return generated keys.
type insertBatchProbe struct {
	readProbe
	commits int
}

// Begin provides a transaction for batches that must verify the number of affected rows.
func (c *insertBatchProbe) Begin() (driver.Tx, error) { return c, nil }

// Commit counts the successful batches on this connection.
func (c *insertBatchProbe) Commit() error {
	c.commits++
	return nil
}

// Rollback keeps a failed batch out of the commit count.
func (*insertBatchProbe) Rollback() error { return nil }

// TestBatchPreservesReturningPlan keeps the single-row cache available to callers that need a generated key.
func TestBatchPreservesReturningPlan(t *testing.T) {
	for _, dialect := range []Dialect{SQLite, Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			conn := &insertBatchProbe{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			m := insertReuseModel()
			q := m.PrepareQuery[int64, insertPlanQuery](nil)(Open(pool, Config{Dialect: dialect})).Query
			rows := []insertReuseRow{{Value: "42"}}
			if err := q.InsertManyWithoutIDs(t.Context(), rows); err != nil || rows[0].ID != 0 || conn.commits != 1 {
				t.Fatal(err, rows, conn.commits)
			}
			if plan := q.plans.insert.Load(); plan != nil {
				t.Fatal("non-returning batch occupied the returning plan", plan)
			}
			if err := q.Insert(t.Context(), &rows[0]); err != nil || rows[0].ID != 42 {
				t.Fatal(err, rows)
			}
			plan := q.plans.insert.Load()
			if plan == nil || plan.column != "id" || !strings.HasSuffix(plan.text, ` RETURNING "id"`) {
				t.Fatal(plan)
			}
		})
	}
}

// TestBatchRejectsInvalidColumn checks that a warm insert plan cannot hide a bad mapping.
func TestBatchRejectsInvalidColumn(t *testing.T) {
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	m := insertReuseModel()
	db := Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse()
	q := m.PrepareQuery[int64, insertPlanQuery](nil)(db).Query
	rows := []insertReuseRow{{Value: "first"}}
	if err := q.InsertManyWithoutIDs(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	plan := q.plans.insert.Load()
	if plan == nil {
		t.Fatal("missing insert plan")
	}
	conn.query = ""
	m.InsertColumns = []string{"bad column"}
	err := q.InsertManyWithoutIDs(t.Context(), rows)
	if err == nil || !strings.Contains(err.Error(), "invalid identifier") || conn.query != "" || q.plans.insert.Load() != plan {
		t.Fatal(err, conn.query, q.plans.insert.Load())
	}
	m.InsertColumns[0] = "value"
	rows[0].Value = "retry"
	if err := q.InsertManyWithoutIDs(t.Context(), rows); err != nil || conn.query != plan.text || len(conn.args) != 1 || conn.args[0].Value != "retry" {
		t.Fatal(err, conn.query, conn.args)
	}
}
