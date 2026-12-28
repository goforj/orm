package orm

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestTablePlans keeps SQL reuse local to one Open, even when sessions share a pool.
func TestTablePlans(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	m := Model[int]{Name: "items", Columns: []string{"id", "value"}}
	generated := m.PrepareQuery[int, planQuery](nil)(d)
	if generated.plans.shared || d.mappings[0].Load() != nil {
		t.Fatal("generated query used a handwritten slot")
	}
	first := m.Query(d).plans
	if first == nil || !first.shared || m.Query(d.Primary()).plans != first || m.Query(Open(pool, Config{Dialect: Postgres})).plans == first {
		t.Fatal("incorrect SQL plan lifetime")
	}
	if (*Model[int])(nil).Query(d).plans != nil || d.mappings.forTable("") != nil || d.mappings.forTable(strings.Repeat("x", 257)) != nil {
		t.Fatal("missing or oversized model consumed a slot")
	}
	for i := 1; i < len(d.mappings); i++ {
		m.Name = fmt.Sprintf("items_%d", i)
		if plan := m.Query(d).plans; plan == nil || plan == first {
			t.Fatal("different logical tables share a slot", i)
		}
	}
	m.Name = "overflow"
	q := m.Query(d).Where("id = ?", 7).Limit(1)
	text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
	if q.plans != nil || err != nil || !strings.Contains(text, `FROM "overflow"`) || !slices.Equal(args, []any{7}) {
		t.Fatal(text, args, err)
	}
	m.Name = "items"
	if m.Query(d).plans != first {
		t.Fatal("a later table evicted the first plan")
	}
}

// TestConcurrentTablePlans checks tenant rules and routing on every reuse of a shared logical name.
func TestConcurrentTablePlans(t *testing.T) {
	type tenantKey struct{}
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	d := Open(pool, Config{
		Dialect: Postgres,
		Table:   func(shard, table string) (string, error) { return shard + "_" + table, nil },
		Policy: func(ctx context.Context, _ Route) ([]Constraint, error) {
			return []Constraint{{Column: "tenant", Value: ctx.Value(tenantKey{})}}, nil
		},
	})
	var workers sync.WaitGroup
	for i := range 64 {
		workers.Go(func() {
			ctx := context.WithValue(t.Context(), tenantKey{}, int64(i))
			shard := []string{"east", "west"}[i%2]
			m := Model[int]{Name: "items", Columns: []string{"id", "tenant", "value"}}
			if i%3 == 0 {
				m.Columns[2] = "label"
			}
			session := d.Shard(shard)
			q, err := secureQuery(ctx, m.Query(session).Where("id = ?", i+1).Limit(1), session, false)
			if err != nil {
				t.Error(err)
				return
			}
			got, args, err := selectFields(ctx, q, session, "", false, m.Columns, nil)
			want := fmt.Sprintf(`SELECT "id","tenant","%s" FROM "%s_items" WHERE "id" = $1 AND "tenant" = $2 LIMIT 1`, m.Columns[2], shard)
			if err != nil || got != want || !slices.Equal(args, []any{i + 1, int64(i)}) {
				t.Error(got, args, err)
			}
		})
	}
	workers.Wait()
	if d.mappings[0].Load() == nil || d.mappings[1].Load() != nil {
		t.Fatal("concurrent admission did not converge on one slot")
	}
}
