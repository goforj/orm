package native

import (
	stdcontext "context"
	"database/sql"
	"os"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestBooleanInputs prevents parameters named true or false from overriding statement flags.
func TestBooleanInputs(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_KEY_SQLITE"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := t.Context()
	if _, err := pool.ExecContext(ctx, "INSERT INTO fixture_signals VALUES (1,true),(2,true),(3,false),(4,false)"); err != nil {
		t.Fatal(err)
	}
	reads := 0
	hooks := orm.Hooks{Before: func(_ stdcontext.Context, _ orm.DB, e orm.Event) error {
		if e.Write || e.Operation != "select" {
			t.Errorf("misclassified read: %+v", e)
		}
		reads++
		return nil
	}}
	q := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Hooks: hooks}).Query[Signals]()
	for _, tc := range []struct {
		active bool
		first  int64
	}{{true, 1}, {false, 3}} {
		rows, err := q.Matching(ctx, tc.active)
		if err != nil || len(rows) != 2 || rows[0].ID != tc.first || rows[1].ID != tc.first+1 {
			t.Fatalf("Matching(%v) returned %v, %v", tc.active, rows, err)
		}
		row, err := q.Earliest(ctx, tc.active)
		if err != nil || row.ID != tc.first {
			t.Fatalf("Earliest(%v) returned %v, %v", tc.active, row, err)
		}
	}
	if reads != 4 {
		t.Fatalf("got %d read events, want 4", reads)
	}
}
