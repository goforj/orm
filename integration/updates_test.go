package integration_test

import (
	"context"
	"errors"

	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestUpdatesExplicitValues checks multi-column binding and arithmetic across supported dialects.
func TestUpdatesExplicitValues(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			owner := int64(7)
			rows := []dashboard.Monitor{{Name: "first", Enabled: true, LastStatus: "up", OwnerID: &owner}, {Name: "second", Enabled: true, LastStatus: "up", OwnerID: &owner}}
			if err := q.InsertMany(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			m := dashboard.Monitor{}.Columns()
			ids := []int64{rows[0].ID, rows[1].ID}
			if n, err := q.WhereIDs(ids).Select(m.Enabled, m.OwnerID).Update(t.Context(), dashboard.Monitor{Enabled: false, OwnerID: nil}); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			for _, original := range rows {
				got, err := q.ByID(t.Context(), original.ID)
				if err != nil || got.Enabled || got.OwnerID != nil || got.LastStatus != "up" || got.Name != original.Name {
					t.Fatal(got, err)
				}
			}
			if n, err := q.WhereID(rows[0].ID).Select(m.LastStatus, m.Name).
				Update(t.Context(), dashboard.Monitor{Name: "renamed", LastStatus: "healthy", Enabled: true}); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			reordered, err := q.ByID(t.Context(), rows[0].ID)
			if err != nil || reordered.Name != "renamed" || reordered.LastStatus != "healthy" || reordered.Enabled {
				t.Fatal(reordered, err)
			}
			if n, err := q.WhereIDs(ids).Filter(m.Enabled.Eq(true)).Update(t.Context(), m.LastStatus.Set("missed")); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereID(rows[1].ID).Update(t.Context(), orm.Changes(m.OwnerID.Set(owner), m.Enabled.Set(true))); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereID(rows[1].ID).Update(t.Context(), orm.Changes(m.LastStatus.Set("counted"), m.OwnerID.Add(3))); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if _, err := q.WhereID(rows[1].ID).Update(t.Context(), m.OwnerID.Add(-2)); err != nil {
				t.Fatal(err)
			}
			got, err := q.ByID(t.Context(), rows[1].ID)
			if err != nil || got.OwnerID == nil || *got.OwnerID != 8 || got.LastStatus != "counted" || !got.Enabled {
				t.Fatal(got, err)
			}
			if n, err := q.WhereIDs(ids).Update(t.Context(), m.Enabled.Set(true).And(m.OwnerID.Set(0), m.LastStatus.Set(""))); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			got, err = q.ByID(t.Context(), rows[0].ID)
			if err != nil || !got.Enabled || got.OwnerID == nil || *got.OwnerID != 0 {
				t.Fatal(got, err)
			}
			if err := q.UpdateOne(t.Context(), rows[0].ID, dashboard.Monitors().OwnerID.SetNull()); err != nil {
				t.Fatal(err)
			}
			got, err = q.ByID(t.Context(), rows[0].ID)
			if err != nil || got.OwnerID != nil || !got.Enabled || got.Name != "renamed" {
				t.Fatal(got, err)
			}
			other, err := q.ByID(t.Context(), rows[1].ID)
			if err != nil || other.OwnerID == nil || *other.OwnerID != 0 {
				t.Fatal(other, err)
			}
		})
	}
}

// TestUpdatesGuardrails rejects unsafe scopes and assignments before executing a statement.
func TestUpdatesGuardrails(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		row := dashboard.Monitor{Name: "unchanged", Enabled: true, LastStatus: "up"}
		if err := q.Insert(t.Context(), &row); err != nil {
			t.Fatal(err)
		}
		filtered := q.WhereID(row.ID)
		m := row.Columns()
		for _, selected := range []orm.Selection[dashboard.Monitor]{
			{}, filtered.Select(nil), filtered.Select(m.ID), filtered.Select(m.Name, m.Name),
			filtered.Select(m.Enabled, orm.Column[dashboard.Monitor, string]{}),
		} {
			if n, err := selected.Update(t.Context(), dashboard.Monitor{}); err == nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		for _, changes := range [][]orm.Assignment[dashboard.Monitor]{nil, {{}}, {m.ID.Set(2)}, {m.Name.Set("a"), m.Name.Set("b")}, {m.LastStatus.Set("bad"), orm.NumberColumn[dashboard.Monitor, int64]{}.Add(1)}} {
			if n, err := filtered.Update(t.Context(), orm.Changes(changes...)); err == nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		for _, unsafe := range []dashboard.MonitorQuery{q, filtered.Limit(1), filtered.Offset(1), filtered.OrderBy("name"), filtered.ForUpdate(), filtered.WithChecks(), filtered.Where("missing = ?", 1)} {
			if n, err := unsafe.Select(m.LastStatus).Update(t.Context(), dashboard.Monitor{}); err == nil || n != 0 {
				t.Fatal(n, err)
			}
			if n, err := unsafe.Update(t.Context(), m.LastStatus.Set("bad")); err == nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		got, err := q.ByID(t.Context(), row.ID)
		if err != nil || got.Name != row.Name || got.LastStatus != row.LastStatus || !got.Enabled || got.OwnerID != nil {
			t.Fatal(got, err)
		}
	})
}

// TestUpdatesVisibility retains mandatory predicates and soft-deletion protection.
func TestUpdatesVisibility(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO accounts VALUES(1,1,'visible',2,NULL),(2,2,'hidden',2,NULL),(3,1,'deleted',2,CURRENT_TIMESTAMP)"); err != nil {
			t.Fatal(err)
		}
		q := catalog.Account{}.Query(db)
		m := catalog.Account{}.Columns()
		for _, change := range []orm.Assignment[catalog.Account]{m.TenantID.Set(2), m.TenantID.Add(1), m.DeletedAt.Set(nil)} {
			if _, err := q.WhereID(1).Update(t.Context(), change); err == nil {
				t.Fatal("protected assignment accepted")
			}
		}
		for _, selected := range []orm.Selection[catalog.Account]{q.WhereID(1).Select(m.TenantID), q.WhereID(1).Select(m.DeletedAt)} {
			if _, err := selected.Update(t.Context(), catalog.Account{}); err == nil {
				t.Fatal("protected selection accepted")
			}
		}
		if n, err := q.WhereIDs([]int64{1, 2, 3}).Select(m.Version, m.Name).Update(t.Context(), catalog.Account{Name: "selected", ID: 9, TenantID: 2}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if got, err := q.ByID(t.Context(), 1); err != nil || got.Version != 0 || got.Name != "selected" || got.TenantID != 1 {
			t.Fatal(got, err)
		}
		if _, err := q.OnlyDeleted().WhereID(3).Update(t.Context(), m.Name.Set("bad")); err == nil {
			t.Fatal("deleted-only write accepted")
		}
		if n, err := q.WhereIDs([]int64{1, 2, 3}).Update(t.Context(), orm.Changes(m.Name.Set("updated"), m.Version.Add(2))); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		var hidden, deleted string
		if err := pool.QueryRow("SELECT name FROM accounts WHERE id=2").Scan(&hidden); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow("SELECT name FROM accounts WHERE id=3").Scan(&deleted); err != nil {
			t.Fatal(err)
		}
		got, err := q.ByID(t.Context(), 1)
		if err != nil || got.Name != "updated" || got.Version != 2 || hidden != "hidden" || deleted != "deleted" {
			t.Fatal(got, hidden, deleted, err)
		}
	})
}

// TestUpdatesHookRollback keeps all assignments inside the operation hook transaction.
func TestUpdatesHookRollback(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		rejected := errors.New("reject update")
		after := 0
		db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, event orm.Event) error {
			if event.Operation == "update" {
				after++
				if event.Rows != 1 {
					t.Errorf("affected rows: %d", event.Rows)
				}
				return rejected
			}
			return nil
		}}})
		q := dashboard.Monitor{}.Query(db)
		row := dashboard.Monitor{Name: "original", Enabled: true, LastStatus: "up"}
		if err := q.Insert(t.Context(), &row); err != nil {
			t.Fatal(err)
		}
		if n, err := q.WhereID(row.ID).Select(row.Columns().LastStatus, row.Columns().Enabled).Update(t.Context(), dashboard.Monitor{LastStatus: "changed"}); n != 0 || !errors.Is(err, rejected) {
			t.Fatal(n, err)
		}
		if n, err := q.WhereID(row.ID).Update(t.Context(), orm.Changes(row.Columns().Enabled.Set(false), row.Columns().LastStatus.Set("changed"))); n != 0 || !errors.Is(err, rejected) {
			t.Fatal(n, err)
		}
		got, err := q.ByID(t.Context(), row.ID)
		if err != nil || !got.Enabled || got.LastStatus != "up" || after != 2 {
			t.Fatal(got, after, err)
		}
	})
}

// TestReusableChanges exercises the same change through keyed, batch and filtered updates.
func TestReusableChanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		q := dashboard.Monitor{}.Query(orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect}))
		m := dashboard.Monitor{}.Columns()
		owner := int64(7)
		rows := []dashboard.Monitor{{Name: "first", OwnerID: &owner}, {Name: "second", OwnerID: &owner}}
		if err := q.InsertMany(ctx, rows); err != nil {
			t.Fatal(err)
		}
		fields := []orm.Assignment[dashboard.Monitor]{m.OwnerID.Add(1), m.Enabled.Set(true)}
		change := orm.Changes(fields...)
		fields[0] = m.Name.Set("changed")
		if err := q.UpdateOne(ctx, rows[0].ID, change); err != nil {
			t.Fatal(err)
		}
		if n, err := q.UpdateEach(ctx, q.Edit(rows[0].ID, change), q.Edit(rows[1].ID, change)); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if n, err := q.WhereID(rows[1].ID).Update(ctx, change); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		for _, row := range rows {
			got, err := q.ByID(ctx, row.ID)
			if err != nil || got.OwnerID == nil || *got.OwnerID != 9 || !got.Enabled || got.Name != row.Name {
				t.Fatal(got, err)
			}
		}
	})
}

// TestTypedWriteOptions checks stale revisions and invalid selectors before any write can escape.
func TestTypedWriteOptions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		_, db := catalogFor(t, dialect)
		q := catalog.Account{}.Query(db)
		a := catalog.Account{}.Columns()
		row := catalog.Account{TenantID: 1, Name: "api"}
		for _, bad := range []orm.DefaultInsert[catalog.Account]{q.Defaults(a.Name), q.Defaults(a.Version, a.Version), q.Defaults(nil)} {
			if _, err := bad.InsertReturning(ctx, row); err == nil {
				t.Fatal("accepted invalid default selector")
			}
		}
		if err := q.Defaults(a.Version).Insert(ctx, &row); err != nil || row.ID == 0 {
			t.Fatal(row, err)
		}
		if err := q.AtVersion(nil, 1).UpdateOne(ctx, row.ID, a.Name.Set("bad")); err == nil {
			t.Fatal("missing version selector")
		}
		if err := q.AtVersion(a.ID, 1).UpdateOne(ctx, row.ID, a.Name.Set("bad")); err == nil {
			t.Fatal("used primary key as revision")
		}
		version := q.AtVersion(a.Version, 1)
		if err := version.UpdateOne(ctx, row.ID, a.Name.Set("updated")); err != nil {
			t.Fatal(err)
		}
		if err := version.UpdateOne(ctx, row.ID, a.Name.Set("stale")); !errors.Is(err, orm.ErrConflict) {
			t.Fatal(err)
		}
		if got, err := q.ByID(ctx, row.ID); err != nil || got.Name != "updated" || got.Version != 2 {
			t.Fatal(got, err)
		}
	})
}

// TestReusableNullableValues keeps a caller's scratch variable from retargeting a filtered update.
func TestReusableNullableValues(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors VALUES (1,'api',true,'up',7),(2,'web',true,'up',9)"); err != nil {
				t.Fatal(err)
			}
			q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
			m := dashboard.Monitor{}.Columns()
			owner := int64(7)
			one := m.OwnerID.Eq(owner)
			owners := m.OwnerID.In(owner)
			owner = 8
			change := m.OwnerID.Set(owner)
			owner = 9
			for _, filter := range []orm.Condition[dashboard.Monitor]{one, owners} {
				if row, err := q.Filter(filter).First(ctx); err != nil || row.ID != 1 {
					t.Errorf("filter changed after construction: %v, %v", row, err)
				}
			}
			if n, err := q.Filter(one).Update(ctx, change); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			got, err := q.Sort(m.ID.Asc()).All(ctx)
			if err != nil || len(got) != 2 || got[0].OwnerID == nil || *got[0].OwnerID != 8 || got[1].OwnerID == nil || *got[1].OwnerID != 9 {
				t.Fatal("wrong owner after update", got, err)
			}
		})
	}
}
