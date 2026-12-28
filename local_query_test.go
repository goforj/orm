package orm

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TestLocalQueryScopeReuse keeps execution scopes independent across concurrent query reuse.
func TestLocalQueryScopeReuse(t *testing.T) {
	var calls atomic.Int64
	db := DB{cfg: &Config{Dialect: Postgres, Policy: func(_ context.Context, route Route) ([]Constraint, error) {
		calls.Add(1)
		if route.Table != "items" || route.Shard != "east" {
			t.Error(route)
		}
		return []Constraint{{Column: "tenant", Value: []byte("east")}}, nil
	}}}
	routed := db
	routed.shard = "east"
	model := Model[int]{Name: "items", Columns: []string{"id", "tenant", "deleted"}, Deleted: "deleted"}
	base := model.PrepareQuery[int, planQuery](nil)(db).WhereID(7).Query
	var workers sync.WaitGroup
	for i := range 8 {
		workers.Go(func() {
			q := base
			q.deletedOnly = i%2 != 0
			if err := secureLocalQuery(t.Context(), &q, routed, false); err != nil {
				t.Error(err)
				return
			}
			if q.db.shard != "east" || len(q.rules) != 1 {
				t.Error(q.db.shard, q.rules)
				return
			}
			text, args, err := selectFields(t.Context(), q, routed, "", false, model.Columns, nil)
			deleted := `"deleted" IS NULL`
			if q.deletedOnly {
				deleted = `"deleted" IS NOT NULL`
			}
			if err != nil || !strings.Contains(text, deleted) || !reflect.DeepEqual(args, []any{7, []byte("east")}) {
				t.Error(text, args, err)
			}
		})
	}
	workers.Wait()
	if calls.Load() != 8 || len(base.rules) != 0 || !base.equality() || base.db.shard != "" || base.deletedOnly {
		t.Fatal(calls.Load(), base.rules, predicates(base), base.db.shard, base.deletedOnly)
	}
}
