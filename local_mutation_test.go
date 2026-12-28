package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// mutationScopeKey separates each execution's mandatory constraint from the reusable query.
type mutationScopeKey struct{}

// localMutationConn checks concurrent mutations without retaining shared argument slices.
type localMutationConn struct {
	driver.Conn
}

// Close releases the test connection when its pool closes.
func (*localMutationConn) Close() error { return nil }

// ExecContext rejects accumulated scopes or bindings borrowed from another execution.
func (*localMutationConn) ExecContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Result, error) {
	tenant := ctx.Value(mutationScopeKey{}).(int)
	want := `UPDATE "items" SET "value"=$1 WHERE "id" = $2 AND "tenant" = $3`
	values := []int64{31, 7, int64(tenant)}
	if text == `DELETE FROM "items" WHERE "id" = $1 AND "tenant" = $2` {
		want, values = text, values[1:]
	}
	if text != want || len(args) != len(values) {
		return nil, fmt.Errorf("unexpected mutation: %s, %v", text, args)
	}
	for i, value := range values {
		if args[i].Value != value {
			return nil, fmt.Errorf("unexpected binding %d: %v", i, args[i].Value)
		}
	}
	return driver.RowsAffected(1), nil
}

// TestLocalMutationScopeReuse keeps each mutation's execution-local state out of its reusable source.
func TestLocalMutationScopeReuse(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &localMutationConn{}})
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	rejected := errors.New("scope rejected")
	db := Open(pool, Config{Dialect: Postgres, Policy: func(ctx context.Context, _ Route) ([]Constraint, error) {
		tenant := ctx.Value(mutationScopeKey{}).(int)
		if tenant < 0 {
			return nil, rejected
		}
		return []Constraint{{Column: "tenant", Value: tenant}}, nil
	}})
	model := Model[int]{Name: "items", Columns: []string{"id", "value", "tenant"}}
	base := model.PrepareQuery[int, planQuery](nil)(db).WhereID(7)
	change := BindColumn[int, int](&model, 1).Set(31)
	var workers sync.WaitGroup
	for tenant := range 16 {
		workers.Go(func() {
			ctx := context.WithValue(t.Context(), mutationScopeKey{}, tenant)
			for range 2 {
				if n, err := base.Update(ctx, change); err != nil || n != 1 {
					t.Error(n, err)
				}
				if n, err := base.Delete(ctx); err != nil || n != 1 {
					t.Error(n, err)
				}
			}
		})
	}
	workers.Wait()
	ctx := context.WithValue(t.Context(), mutationScopeKey{}, -1)
	if n, err := base.Update(ctx, change); n != 0 || !errors.Is(err, rejected) {
		t.Fatal(n, err)
	}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), mutationScopeKey{}, 1))
	cancel()
	if n, err := base.Delete(ctx); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
	if len(base.rules) != 0 || !base.equality() || base.deletedOnly || base.db != db {
		t.Fatal("mutation changed its reusable source", base.rules, predicates(base.Query))
	}
}
