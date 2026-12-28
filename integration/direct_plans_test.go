package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"goforj.dev/orm"
)

// directCheck uses one mapping without any lifecycle methods.
type directCheck struct {
	ID     int64
	Status string
}

// rejectedCheck maps the same physical row with an additional veto.
type rejectedCheck directCheck

// AfterCreate aborts after SQL so the test can detect a skipped hook or a missing transaction.
func (*rejectedCheck) AfterCreate(context.Context, orm.DB) error { return orm.ErrScope }

// TestDirectPlanOwnership binds two Go types to the same SQL shape in both admission orders.
func TestDirectPlanOwnership(t *testing.T) {
	for _, hooksFirst := range []bool{false, true} {
		pool := poolFor(t, orm.SQLite)
		db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
		plain := orm.Model[directCheck]{
			Name: "checks", Columns: []string{"id", "status"},
			ID:     func(r *directCheck) *int64 { return &r.ID },
			Bind:   func(r *directCheck, dest []any) { dest[0], dest[1] = &r.ID, &r.Status },
			Values: func(r *directCheck, args []any) { args[0] = r.Status },
		}
		hooked := orm.Model[rejectedCheck]{
			Name: plain.Name, Columns: plain.Columns,
			ID:     func(r *rejectedCheck) *int64 { return &r.ID },
			Bind:   func(r *rejectedCheck, dest []any) { plain.Bind((*directCheck)(r), dest) },
			Values: func(r *rejectedCheck, args []any) { plain.Values((*directCheck)(r), args) },
		}
		ctx := t.Context()
		accepted := directCheck{Status: "inserted"}
		for _, reject := range []bool{hooksFirst, !hooksFirst} {
			if reject {
				row := rejectedCheck{Status: "rejected"}
				if err := hooked.Query(db).Insert(ctx, &row); !errors.Is(err, orm.ErrScope) || row.ID != 0 {
					t.Fatal(row, err)
				}
			} else if err := plain.Query(db).Insert(ctx, &accepted); err != nil || accepted.ID == 0 {
				t.Fatal(accepted, err)
			}
		}
		if n, err := plain.Query(db).Count(ctx); err != nil || n != 1 {
			t.Fatal("hook did not roll back", n, err)
		}
		q := plain.Query(db)
		if got, err := q.ByID(ctx, accepted.ID); err != nil || got != accepted {
			t.Fatal(got, err)
		}
		if got, err := hooked.Query(db).ByID(ctx, accepted.ID); err != nil || got != rejectedCheck(accepted) {
			t.Fatal(got, err)
		}
		if _, err := q.Where("status = ?", "rejected").ByID(ctx, accepted.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("dropped predicate", err)
		}
		if _, err := q.Limit(0).ByID(ctx, accepted.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("dropped limit", err)
		}
		plain.Keys = []string{"missing"}
		if _, err := q.ByID(ctx, accepted.ID); err == nil {
			t.Fatal("accepted an unmapped key")
		}
	}
}
