package orm

import (
	"database/sql"
	"reflect"
	"testing"
)

// reportNamedInt keeps named destinations on their original binding path.
type reportNamedInt int64

// TestPlainReportType excludes destinations that could retain mutable state or provide scanners.
func TestPlainReportType(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[int64](), reflect.TypeFor[string](), reflect.TypeFor[bool](), reflect.TypeFor[float64](),
	} {
		if !plainReportType(typ) {
			t.Errorf("expected a scalar destination for %s", typ)
		}
	}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[reportNamedInt](), reflect.TypeFor[*int64](), reflect.TypeFor[[]byte](), reflect.TypeFor[any](),
	} {
		if plainReportType(typ) {
			t.Errorf("unexpected scalar destination for %s", typ)
		}
	}
}

// TestPlainProjectionCursorErrors preserves exhaustion, conversion failures and empty results.
func TestPlainProjectionCursorErrors(t *testing.T) {
	for _, mode := range []string{"success", "empty", "next", "conversion", "close"} {
		t.Run(mode, func(t *testing.T) {
			conn := &preparedScalarConn{mode: mode}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			model := Model[int]{Name: "items", Columns: []string{"id"}}
			query := model.Query(Open(pool, Config{Dialect: SQLite})).Where("id > ?", 0)
			type result struct{ ID int64 }
			rows, err := ProjectWith[result](t.Context(), query)
			switch mode {
			case "success":
				if err != nil || len(rows) != 2 || rows[0].ID != 42 || rows[1].ID != 43 || conn.next != 3 {
					t.Fatal(rows, err, conn.next)
				}
			case "empty":
				if err != nil || rows == nil || len(rows) != 0 || cap(rows) != 0 {
					t.Fatal(rows, err)
				}
			default:
				if err == nil || rows != nil {
					t.Fatal(rows, err)
				}
			}
			if conn.cursors != 1 {
				t.Fatalf("closed %d cursors", conn.cursors)
			}
		})
	}
}

// TestReportScratchEligibility excludes hidden state and callers that do not reuse projection bindings.
func TestReportScratchEligibility(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id", "name"}}
	query := model.Query(DB{})
	type scalar struct {
		ID   int64
		Name string
	}
	fields, err := reportProjection[scalar](query, nil, reportField)
	if err != nil || !fields.reuse {
		t.Fatal(fields.reuse, err)
	}
	for _, limit := range []int{0, 1} {
		fields, err = reportProjection[scalar](query.Limit(limit), nil, reportField)
		if err != nil || fields.reuse {
			t.Fatal(limit, fields.reuse, err)
		}
	}
	if invalid, err := reportProjection[int](query, nil, reportField); err == nil || invalid.reuse {
		t.Fatal(invalid.reuse, err)
	}
	type hidden struct {
		ID    int64
		state [4096]byte
	}
	hiddenFields, err := reportProjection[hidden](query, nil, reportField)
	if err != nil || hiddenFields.reuse {
		t.Fatal(hiddenFields.reuse, err)
	}
	type ignored struct {
		ID    int64
		State string `db:"-"`
	}
	ignoredFields, err := reportProjection[ignored](query, nil, reportField)
	if err != nil || ignoredFields.reuse {
		t.Fatal(ignoredFields.reuse, err)
	}
}
