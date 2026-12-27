package orm

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
)

// TestInsertStagingInvalidQuery preserves validation before incomplete mappings are inspected.
func TestInsertStagingInvalidQuery(t *testing.T) {
	want := errors.New("invalid query")
	query := Query[int]{model: &Model[int]{}, err: want}
	row := 1
	if err := query.Insert(t.Context(), &row); !errors.Is(err, want) || row != 1 {
		t.Fatal(row, err)
	}
}

// TestInsertStagingBindingWidth preserves mappings adjusted by a binding callback.
func TestInsertStagingBindingWidth(t *testing.T) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	model := insertReuseModel()
	model.Bind = func(row *insertReuseRow, dest []any) {
		dest[0], dest[1] = &row.ID, &row.Value
		model.InsertColumns = []string{"value", "extra"}
	}
	model.Values = func(row *insertReuseRow, args []any) {
		if len(args) != 2 || cap(args) != 2 {
			t.Fatalf("changed mapping shape: len=%d cap=%d", len(args), cap(args))
		}
		args[0], args[1] = row.Value, "extra"
	}
	row := insertReuseRow{Value: "first"}
	if err := model.Query(Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse()).Insert(t.Context(), &row); err != nil || row.ID != 1 {
		t.Fatal(row, err)
	}
}

// TestInsertStagingOwnership keeps retained callback storage private to each insert.
func TestInsertStagingOwnership(t *testing.T) {
	for _, width := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9} {
		for _, bind := range []bool{false, true} {
			t.Run(fmt.Sprintf("width%d/bind%t", width, bind), func(t *testing.T) {
				conn := &insertReuseConn{}
				pool := sql.OpenDB(batchConnector{conn: conn})
				defer pool.Close()
				model := insertReuseModel()
				model.Columns = []string{"id", "a", "b", "c", "d", "e", "f", "g", "h", "i"}[:width+1]
				var retainedArgs, retainedDest [][]any
				var retainedRows []*insertReuseRow
				model.Values = func(row *insertReuseRow, args []any) {
					if len(args) != width || cap(args) != width {
						t.Fatalf("argument shape: len=%d cap=%d", len(args), cap(args))
					}
					for i := range args {
						args[i] = row.Value
					}
					retainedArgs = append(retainedArgs, args)
					retainedRows = append(retainedRows, row)
				}
				if bind {
					model.Bind = func(row *insertReuseRow, dest []any) {
						if *row != (insertReuseRow{}) || len(dest) != width+1 || cap(dest) != width+1 {
							t.Fatalf("decoder probe: row=%+v len=%d cap=%d", row, len(dest), cap(dest))
						}
						dest[0] = &row.ID
						for i := 1; i < len(dest); i++ {
							dest[i] = &row.Value
						}
						retainedDest = append(retainedDest, dest)
					}
				}
				query := model.Query(Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse())
				first := insertReuseRow{Value: "first"}
				if err := query.Insert(t.Context(), &first); err != nil {
					t.Fatal(err)
				}
				saved := slices.Clone(retainedArgs[0])
				second := insertReuseRow{Value: "second"}
				if err := query.Insert(t.Context(), &second); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(retainedArgs[0], saved) || retainedRows[0] == retainedRows[1] || first.ID != 1 || second.ID != 2 {
					t.Fatal("later insert changed retained storage", first, second)
				}
				retainedRows[0].Value = "retained"
				if first.Value != "first" || second.Value != "second" {
					t.Fatal("caller row aliases callback staging", first, second)
				}
				if bind && retainedDest[0][0] == retainedDest[1][0] {
					t.Fatal("decoder probe reused across calls")
				}
			})
		}
	}
}

// BenchmarkInsertStaging isolates owned row and argument storage from database latency.
func BenchmarkInsertStaging(b *testing.B) {
	conn := &insertReuseConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	model := insertReuseModel()
	model.Columns = []string{"id", "a", "b", "c", "d"}
	model.Bind = func(row *insertReuseRow, args []any) {
		args[0], args[1], args[2], args[3], args[4] = &row.ID, &row.Value, &row.Value, &row.Value, &row.Value
	}
	model.Values = func(row *insertReuseRow, args []any) {
		args[0], args[1], args[2], args[3] = row.Value, true, int64(1), nil
	}
	query := model.Query(Open(pool, Config{Dialect: MySQL}).WithoutAutomaticStatementReuse())
	b.ReportAllocs()
	for b.Loop() {
		row := insertReuseRow{Value: "new"}
		if err := query.Insert(b.Context(), &row); err != nil {
			b.Fatal(err)
		}
	}
}
