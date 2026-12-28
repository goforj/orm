package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestGeneratedKeyExecution keeps retained key bindings independent across concurrent executions.
func TestGeneratedKeyExecution(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	root := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	columns := dashboard.Monitors()
	if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled) VALUES(1,'reserved',true)"); err != nil {
		t.Fatal(err)
	}
	var scopes [8]dashboard.MonitorQuery
	for i := range scopes {
		id, name := int64(2048+i*17), fmt.Sprint("key-", i)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(?,?,true,?)", id, name, name); err != nil {
			t.Fatal(err)
		}
		scopes[i] = root.WhereID(id)
	}
	t.Run("concurrent", func(t *testing.T) {
		for i, scope := range scopes {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				ctx, id, name := t.Context(), int64(2048+i*17), fmt.Sprint("key-", i)
				if count, err := scope.Count(ctx); err != nil || count != 1 {
					t.Fatal("count", count, err)
				}
				if row, err := scope.First(ctx); err != nil || row.ID != id || row.Name != name || row.LastStatus != name {
					t.Fatal("first", row, err)
				}
				if n, err := scope.Update(ctx, columns.Name.Set("reserved")); err == nil || n != 0 {
					t.Fatal("duplicate update", n, err)
				}
				if n, err := scope.Update(ctx, columns.LastStatus.Set(name+"-updated")); err != nil || n != 1 {
					t.Fatal("update after failure", n, err)
				}
				if row, err := scope.ByID(ctx, id); err != nil || row.ID != id || row.Name != name || row.LastStatus != name+"-updated" {
					t.Fatal("by ID after update", row, err)
				}
				if n, err := scope.Delete(ctx); err != nil || n != 1 {
					t.Fatal("delete", n, err)
				}
				if count, err := scope.Count(ctx); err != nil || count != 0 {
					t.Fatal("count after delete", count, err)
				}
				if row, err := scope.First(ctx); !errors.Is(err, sql.ErrNoRows) || row.ID != 0 {
					t.Fatal("first after delete", row, err)
				}
			})
		}
	})
}

// TestGeneratedInsertScope checks shared insert queries after a rejected operation and under concurrent policies.
func TestGeneratedInsertScope(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		type tenantKey struct{}
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{
			Dialect: dialect,
			Policy: func(ctx context.Context, _ orm.Route) ([]orm.Constraint, error) {
				return []orm.Constraint{{Column: "owner_id", Value: ctx.Value(tenantKey{})}}, nil
			},
		})
		q := dashboard.Monitor{}.Query(db)
		for i := 1; i <= 4; i++ {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				owner, other := int64(i), int64(i+10)
				ctx := context.WithValue(t.Context(), tenantKey{}, owner)
				row := dashboard.Monitor{Name: fmt.Sprint("owned-", i), OwnerID: &other}
				if err := q.Insert(ctx, &row); !errors.Is(err, orm.ErrScope) || row.ID != 0 {
					t.Fatal("rejected insert", row, err)
				}
				row.OwnerID = &owner
				if err := q.Insert(ctx, &row); err != nil || row.ID == 0 {
					t.Fatal("insert after rejection", row, err)
				}
				batch := []dashboard.Monitor{{Name: row.Name + "-batch", OwnerID: &owner}}
				if err := q.InsertMany(ctx, batch); err != nil || batch[0].ID == 0 {
					t.Fatal("batch insert", batch, err)
				}
				saved, err := q.InsertReturning(ctx, dashboard.Monitor{Name: row.Name + "-return", OwnerID: &owner})
				if err != nil || saved.ID == 0 || saved.OwnerID == nil || *saved.OwnerID != owner {
					t.Fatal("insert with readback", saved, err)
				}
				if n, err := q.Count(ctx); err != nil || n != 3 {
					t.Fatal("owner count", n, err)
				}
			})
		}
	})
}
