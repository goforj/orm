package orm

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"testing"
)

// storedFlag uses the opposite database representation to catch conversions to bool.
type storedFlag bool

// Value leaves flag encoding to database/sql.
func (s storedFlag) Value() (driver.Value, error) { return !bool(s), nil }

// TestBooleanOperands checks that branches and prepared plans keep the requested value.
func TestBooleanOperands(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "published"}}
	start := m.PrepareQuery[int, planQuery](nil)
	db := DB{cfg: &Config{Dialect: Postgres}}
	flag := BindColumn[int, bool](&m, 1)
	id := BindColumn[int, int](&m, 0)
	for _, bit := range []bool{true, false} {
		name := "false"
		if bit {
			name = "true"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base := start(db).Query.Filter(flag.Eq(bit))
			for range 32 {
				for _, test := range []struct {
					q     Query[int]
					where string
					want  []any
				}{
					{base, `"published" = $1`, []any{bit}},
					{base.Filter(id.Gt(5)), `"published" = $1 AND "id" > $2`, []any{bit, 5}},
					{base.Filter(flag.Ne(!bit)), `"published" = $1 AND "published" <> $2`, []any{bit, !bit}},
					{start(db).Query.Filter(flag.In(!bit)), `"published" IN ($1)`, []any{!bit}},
					{start(db).Query.Filter(flag.In(bit, !bit)), `"published" IN ($1,$2)`, []any{bit, !bit}},
					{start(db).Query.Filter(flag.Eq(bit).Or(flag.Eq(!bit))), `("published" = $1 OR "published" = $2)`, []any{bit, !bit}},
					{base, `"published" = $1`, []any{bit}},
				} {
					text, args, err := selectSQL(t.Context(), test.q, db, "COUNT(*)", true)
					if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE `+test.where || !reflect.DeepEqual(args, test.want) {
						t.Fatal(text, args, err)
					}
					if len(args) == 1 && cap(args) != 1 {
						t.Fatal("binding has spare capacity", cap(args))
					}
				}
			}
		})
	}
}

// rewritingConn simulates a driver that changes a binding during argument validation.
type rewritingConn struct{ writeCaptureConn }

// CheckNamedValue forces a replacement to expose storage shared across calls.
func (*rewritingConn) CheckNamedValue(arg *driver.NamedValue) error {
	arg.Value = !arg.Value.(bool)
	return nil
}

// TestBooleanDriverOwnership exercises cold and cached writes using the same saved condition.
func TestBooleanDriverOwnership(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "published"}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &rewritingConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: Postgres})
	flag := BindColumn[int, bool](&m, 1)
	for _, bit := range []bool{true, false} {
		saved := flag.Eq(bit)
		for range 2 {
			q := start(db).Query.Filter(saved)
			if n, err := q.Delete(t.Context()); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if len(conn.args) != 1 || conn.args[0].Value != !bit || saved.args[0] != bit || flag.Eq(bit).args[0] != bit {
				t.Fatal(conn.args, saved.args)
			}
		}
	}
}

// TestBooleanOperandTypes preserves named encoders and nullable snapshots.
func TestBooleanOperandTypes(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"published"}}
	named := BindColumn[int, storedFlag](&m, 0).Eq(storedFlag(true))
	if v, ok := named.args[0].(storedFlag); !ok || !bool(v) {
		t.Fatal(named.args)
	}
	bit := true
	nullable := BindColumn[int, *bool](&m, 0)
	captured := nullable.Eq(&bit)
	bit = false
	if !*captured.args[0].(*bool) || nullable.Eq(nil).args[0] != (*bool)(nil) {
		t.Fatal("nullable binding changed")
	}
}

// BenchmarkConditionBindings separates freshly captured values from reused query filters.
func BenchmarkConditionBindings(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "published"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	flag := BindColumn[int, bool](&m, 1)
	id := BindColumn[int, int](&m, 0)
	nullable := BindColumn[int, *bool](&m, 1)
	bit := true
	for _, mode := range []string{"bool", "int", "boxed", "nullable", "mixed", "reuse", "unprepared"} {
		b.Run(mode, func(b *testing.B) {
			start := m.PrepareQuery[int, planQuery](nil)
			frozen := []Condition[int]{flag.Eq(true), id.Gte(5)}
			b.ReportAllocs()
			for b.Loop() {
				q := start(db).Query
				switch mode {
				case "bool":
					q = q.Filter(flag.Eq(true))
				case "int":
					q = q.Filter(id.Eq(5))
				case "boxed":
					q = q.Filter(id.Eq(1024))
				case "nullable":
					q = q.Filter(nullable.Eq(&bit))
				case "unprepared":
					q = m.Query(db).Filter(flag.Eq(true))
				case "mixed":
					q = q.Filter(flag.Eq(true), id.Gte(5))
				case "reuse":
					q = q.Filter(frozen...)
				}
				if text, args, err := selectSQL(b.Context(), q, db, "COUNT(*)", true); err != nil || text == "" || len(args) == 0 {
					b.Fatal(text, args, err)
				}
			}
		})
	}
}
