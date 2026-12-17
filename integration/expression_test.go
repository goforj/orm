package integration_test

import (
	"context"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestMappedExpressions exercises normalization, column comparisons and portable null ordering under policy.
func TestMappedExpressions(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			root := dashboard.Monitor{}.Query(db)
			firstOwner, secondOwner, thirdOwner := int64(10), int64(20), int64(30)
			rows := []dashboard.Monitor{{Name: " Z ", Enabled: true, OwnerID: &firstOwner}, {Name: " a ", Enabled: true, OwnerID: &secondOwner}, {Name: "a", Enabled: false, OwnerID: &thirdOwner}}
			if err := root.InsertMany(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			db = orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(_ context.Context, route orm.Route) ([]orm.Constraint, error) {
				if route.Table != "monitors" {
					return nil, nil
				}
				return []orm.Constraint{{Column: "enabled", Value: true}}, nil
			}})
			q := dashboard.Monitor{}.Query(db)
			if _, err := pool.Exec("INSERT INTO checks(monitor_id,status) SELECT id,' UP ' FROM monitors"); err != nil {
				t.Fatal(err)
			}
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			name := m.Name.Trim().Lower()
			path := dashboard.Monitor{}.WithChecks().Filter(c.Status.Trim().Lower().Eq("up"))
			if n, err := q.WhereHas(path).Count(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			loaded, err := q.With(path.Sort(c.Status.Trim().Asc().NullsLast())).All(t.Context())
			if err != nil || len(loaded) != 2 || len(loaded[0].Checks) != 1 {
				t.Fatal(loaded, err)
			}
			got, err := q.Filter(name.Matches("A"), m.ID.Compare(orm.LT, m.OwnerID)).All(t.Context())
			if err != nil || len(got) != 1 || got[0].Name != " a " {
				t.Fatal(got, err)
			}
			// Raw fixture setup gives one row a nullable sort value without relying on zero-value inserts.
			if _, err := pool.Exec("UPDATE monitors SET owner_id = NULL WHERE name = ' Z '"); err != nil {
				t.Fatal(err)
			}
			got, err = q.Sort(m.OwnerID.Asc().NullsLast(), name.Desc(), m.ID.Asc()).All(t.Context())
			if err != nil || len(got) != 2 || got[0].Name != " a " || got[1].Name != " Z " {
				t.Fatal(got, err)
			}
			if n, err := q.Filter(name.In("a", "z")).Count(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereAny(q.Filter(name.Eq("a")), q.Filter(name.Eq("z"))).Delete(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := root.Count(t.Context()); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestComputedFields checks parameter order, nullable fallbacks and ordering by the first available value.
func TestComputedFields(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,owner_id) VALUES(1,' A ',true,7),(2,' B ',true,NULL),(3,' C ',false,1)"); err != nil {
				t.Fatal(err)
			}
			q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Where("enabled = ?", true)
			type item struct {
				Label           string
				Owner, Priority int64
			}
			m := dashboard.Monitor{}.Columns()
			ids := m.ID.From(q)
			if first, err := ids.Min(ctx); err != nil || first == nil || *first != 1 {
				t.Fatal(first, err)
			}
			if missing, err := m.ID.From(q.WhereID(99)).Max(ctx); err != nil || missing != nil {
				t.Fatal(missing, err)
			}
			if owners, err := m.OwnerID.From(q.Sort(m.ID.Asc())).All(ctx); err != nil || len(owners) != 2 || owners[0] == nil || *owners[0] != 7 || owners[1] != nil {
				t.Fatal(owners, err)
			}
			if count, err := q.Filter(m.OwnerID.Compare(orm.GT, m.ID)).Count(ctx); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			priority := m.OwnerID.Coalesce(m.ID)
			var r, other item
			rows, err := q.Filter(priority.Gt(1)).Sort(priority.Asc(), m.ID.Desc()).Report(&r).
				Field(m.Name.Trim().Lower(), &r.Label).OrDefault(m.OwnerID, 42, &r.Owner).Field(priority, &r.Priority).All(ctx)
			if err != nil || len(rows) != 2 || rows[0] != (item{"b", 42, 2}) || rows[1] != (item{"a", 7, 7}) {
				t.Fatal(rows, err)
			}
			if _, err := q.Report(&r).Field(m.Name, &other.Label).All(ctx); err == nil {
				t.Fatal("accepted foreign destination")
			}
			for _, expr := range []string{"COALESCE(owner_id,unknown)", "COALESCE(owner_id,0)", "COALESCE(id,name,owner_id)", "COALESCE(id,?)", "COALESCE(id,)", "COALESCE(id,owner_id))", "COALESCE(id,owner_id);DELETE"} {
				if _, err := q.OrderBy(expr).All(ctx); err == nil {
					t.Fatal(expr)
				}
			}
		})
	}
}

// TestExpressionReads checks computed values and nullable extrema without relying on driver conversions.
func TestExpressionReads(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,owner_id) VALUES(1,' API ',true,7),(2,'Web',true,NULL),(3,'api',false,NULL)"); err != nil {
				t.Fatal(err)
			}
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			m := dashboard.Monitor{}.Columns()
			normalized := m.Name.Trim().Lower()
			if values, err := normalized.From(q.Sort(m.ID.Asc())).All(ctx); err != nil || len(values) != 3 || values[0] != "api" || values[1] != "web" {
				t.Fatal(values, err)
			}
			if first, err := normalized.From(q.WhereID(1)).First(ctx); err != nil || first != "api" {
				t.Fatal(first, err)
			}
			if values, err := normalized.From(q.Sort(normalized.Asc())).Distinct(ctx); err != nil || len(values) != 2 || values[0] != "api" {
				t.Fatal(values, err)
			}
			if owners, err := m.OwnerID.From(q.Sort(m.OwnerID.Asc().NullsLast())).Distinct(ctx); err != nil || len(owners) != 2 || owners[0] == nil || *owners[0] != 7 || owners[1] != nil {
				t.Fatal(owners, err)
			}
			if owners, err := m.OwnerID.From(q.Sort(m.OwnerID.Desc().NullsFirst()).Limit(1)).Distinct(ctx); err != nil || len(owners) != 1 || owners[0] != nil {
				t.Fatal(owners, err)
			}
			if _, err := m.OwnerID.From(q.Sort(m.OwnerID.Asc().NullsLast(), m.ID.Asc())).Distinct(ctx); err == nil {
				t.Fatal("distinct accepted a second sort column")
			}
			if _, err := normalized.From(q.Sort(m.ID.Asc())).Distinct(ctx); err == nil {
				t.Fatal("distinct ordered by an unrelated key")
			}
			if _, err := normalized.From(q.WithChecks()).All(ctx); err == nil {
				t.Fatal("scalar read with eager loads")
			}
			if value, err := normalized.From(q).Min(ctx); err != nil || value == nil || *value != "api" {
				t.Fatal(value, err)
			}
			if maxOwner, err := m.OwnerID.From(q).Max(ctx); err != nil || maxOwner == nil || *maxOwner != 7 {
				t.Fatal(maxOwner, err)
			}
			for _, source := range []dashboard.MonitorQuery{q.WhereID(99), q.WhereID(2)} {
				if minOwner, err := m.OwnerID.From(source).Min(ctx); err != nil || minOwner != nil {
					t.Fatal(minOwner, err)
				}
			}
			if owner, err := m.OwnerID.Coalesce(m.ID).From(q.WhereID(2)).First(ctx); err != nil || owner != 2 {
				t.Fatal(owner, err)
			}
			if _, err := pool.Exec("INSERT INTO checks(id,monitor_id,status) VALUES(1,1,'API')"); err != nil {
				t.Fatal(err)
			}
			c := dashboard.Check{}.Columns()
			checks := dashboard.Check{}.Query(db)
			if count, err := q.Filter(normalized.InQuery(checks, c.Status.Lower())).Count(ctx); err != nil || count != 2 {
				t.Fatal(count, err)
			}

		})
	}
}
