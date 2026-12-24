//go:build soak

package integration_test

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/catalog"
)

var (
	soakSeed = flag.Uint64("soak-seed", 105, "first integrity seed")
	soakOne  = flag.Bool("soak-one", false, "replay only the first seed")
)

// TestIntegritySoak runs the same workload on each driver. A seed fixes the
// competing writes, but the database decides which writer wins each round.
func TestIntegritySoak(t *testing.T) {
	dialect := orm.SQLite
	switch os.Getenv("ORM_TEST_SERVER") {
	case "", "sqlite":
	case "postgres":
		dialect = orm.Postgres
	case "mysql", "mariadb":
		dialect = orm.MySQL
	default:
		t.Fatal("unknown ORM_TEST_SERVER")
	}
	if dialect == orm.Postgres && os.Getenv("ORM_POSTGRES_DSN") == "" ||
		dialect == orm.MySQL && os.Getenv("ORM_MYSQL_DSN") == "" {
		t.Fatalf("missing disposable %s server", dialect)
	}
	for i := range 32 {
		seed := *soakSeed + uint64(i)
		t.Run(fmt.Sprintf("%s/seed-%d", dialect, seed), func(t *testing.T) {
			t.Run("records", func(t *testing.T) { runMonitorSequence(t, dialect, seed, 256) })
			t.Run("membership", func(t *testing.T) { runMembershipSequence(t, dialect, seed, 256) })
			t.Run("cursor", func(t *testing.T) { soakCursor(t, dialect, seed) })
			t.Run("writers", func(t *testing.T) { soakWriters(t, dialect, seed) })
		})
		if *soakOne {
			break
		}
	}
}

type soakRow struct {
	ID    recordCode
	Label *recordCode
}

// soakCursor gives each key a neighbor whose physical ID equals its decoded
// value. Committed changes must survive a nested deletion that rolls back.
func soakCursor(t *testing.T, dialect orm.Dialect, seed uint64) {
	pool := poolFor(t, dialect)
	ctx := t.Context()
	if _, err := pool.Exec("CREATE TEMPORARY TABLE coded_pages (id VARCHAR(64) PRIMARY KEY, label VARCHAR(64))"); err != nil {
		t.Fatal(err)
	}
	model := orm.Model[soakRow]{
		Name: "coded_pages", Columns: []string{"id", "label"}, InsertColumns: []string{"id", "label"},
		Bind:   func(r *soakRow, d []any) { d[0], d[1] = &r.ID, &r.Label },
		Values: func(r *soakRow, d []any) { d[0], d[1] = r.ID, r.Label },
	}
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	q := model.Query(db)
	rng := rand.New(rand.NewPCG(seed, 3))
	labels := []*recordCode{nil, new(recordCode("")), new(recordCode("a")), new(recordCode("stored-a"))}
	want := make(map[string]sql.NullString)
	var records []soakRow
	for i := range 8 {
		for _, prefix := range []string{"", "stored-"} {
			// InsertMany accepts stored values for pointer-only codecs and returns decoded keys.
			id := "stored-" + prefix + fmt.Sprint(i)
			records = append(records, soakRow{ID: recordCode(id)})
			want[id] = sql.NullString{}
		}
	}
	if err := q.InsertMany(ctx, records); err != nil {
		t.Fatal(err)
	}
	for i, row := range records {
		wantID := fmt.Sprint(i / 2)
		if i%2 != 0 {
			wantID = "stored-" + wantID
		}
		if string(row.ID) != wantID {
			t.Fatalf("insert %d: decoded %q, want %q", i, row.ID, wantID)
		}
	}
	cancel := errors.New("undo deletion")
	for step := range 32 {
		row := records[rng.IntN(len(records))]
		row.Label = labels[rng.IntN(len(labels))]
		key := "stored-" + string(row.ID)
		expected := sql.NullString{}
		if row.Label != nil {
			expected = sql.NullString{Valid: true, String: "stored-" + string(*row.Label)}
		}
		err := db.Transaction(ctx, func(tx orm.DB) error {
			if err := model.Query(tx).Save(ctx, &row); err != nil {
				return err
			}
			err := tx.Transaction(ctx, func(child orm.DB) error {
				if err := model.Query(child).DeleteRecord(ctx, &row); err != nil {
					return err
				}
				// The original physical key must be gone before rollback.
				remaining, err := model.Query(child).Where("id = ?", key).Count(ctx)
				if err != nil {
					return err
				}
				if remaining != 0 {
					return fmt.Errorf("deleted key %s still present", key)
				}
				return cancel
			})
			if !errors.Is(err, cancel) {
				return fmt.Errorf("expected child rollback, got %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("step %d key %s: %v", step, key, err)
		}
		want[key] = expected
		desc := rng.IntN(2) == 0
		size := 1 + rng.IntN(7)
		ordered := q.OrderBy("label").OrderByDesc("id")
		order := "label ASC,id DESC"
		if desc {
			ordered = q.OrderByDesc("label").OrderBy("id")
			order = "label DESC,id ASC"
		}
		ids := storedPage(t, pool, order, want, step)
		var after *soakRow
		for start := 0; start < len(ids); start += size {
			page, more, err := ordered.Limit(size).PageAfter(ctx, after)
			end := min(start+size, len(ids))
			if err != nil || len(page) != end-start || more != (end < len(ids)) {
				t.Fatalf("step %d order %s offset %d limit %d: got %d more=%t err=%v", step, order, start, size, len(page), more, err)
			}
			for j, got := range page {
				if "stored-"+string(got.ID) != ids[start+j] {
					t.Fatalf("step %d order %s offset %d: decoded %q, expected physical %q", step, order, start+j, got.ID, ids[start+j])
				}
			}
			after = &page[len(page)-1]
		}
	}
}

// storedPage verifies physical encodings before using the driver's own NULL ordering as the cursor reference.
func storedPage(t *testing.T, pool *sql.DB, order string, want map[string]sql.NullString, step int) []string {
	t.Helper()
	rows, err := pool.QueryContext(t.Context(), "SELECT id,label FROM coded_pages ORDER BY "+order)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		var label sql.NullString
		if err := rows.Scan(&id, &label); err != nil {
			t.Fatal(err)
		}
		if expected, ok := want[id]; !ok || label != expected {
			t.Fatalf("step %d key %s: stored %+v expected %+v (known=%t)", step, id, label, expected, ok)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) != len(want) {
		t.Fatalf("step %d: physical IDs %v, expected %d", step, ids, len(want))
	}
	return ids
}

// soakWriters checks every winning payload, revision and untouched neighbor
// directly through database/sql, including an out-of-scope tenant.
func soakWriters(t *testing.T, dialect orm.Dialect, seed uint64) {
	pool := writerPool(t, dialect)
	table := fmt.Sprintf("soak_writers_%d", time.Now().UnixNano())
	if _, err := pool.Exec("CREATE TABLE " + table + " (id BIGINT PRIMARY KEY,tenant_id BIGINT NOT NULL,name VARCHAR(80) NOT NULL,version BIGINT NOT NULL,deleted_at TIMESTAMP NULL)"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec("DROP TABLE " + table); err != nil {
			t.Error(err)
		}
	}()
	if _, err := pool.Exec("INSERT INTO " + table + " VALUES(1,1,'a',0,NULL),(2,1,'b',0,NULL),(3,2,'c',0,NULL)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{
		Dialect: dialect,
		Table:   func(string, string) (string, error) { return table, nil },
		Policy:  tenantPolicy,
	}).Shard("1")
	q := catalog.Account{}.Query(db)
	type account struct {
		id, tenant, version int64
		name                string
	}
	want := []account{{1, 1, 0, "a"}, {2, 1, 0, "b"}, {3, 2, 0, "c"}}
	rng := rand.New(rand.NewPCG(seed, 4))
	ctx := t.Context()
	for round := range 12 {
		row := &want[rng.IntN(2)]
		results := make([]error, 2+rng.IntN(5))
		names := make([]string, len(results))
		var group sync.WaitGroup
		start := make(chan struct{})
		for i := range results {
			names[i] = fmt.Sprintf("round-%d-writer-%d", round, i)
			group.Go(func() {
				<-start
				results[i] = q.CompareAndSwap(ctx, row.id, "version", row.version, catalog.AccountNameUpdate{Name: names[i]})
			})
		}
		close(start)
		group.Wait()
		winner := -1
		for i, err := range results {
			if err == nil && winner < 0 {
				winner = i
				continue
			}
			if !errors.Is(err, orm.ErrConflict) {
				t.Fatalf("round %d expected one winner: %v", round, results)
			}
		}
		if winner < 0 {
			t.Fatalf("round %d no winner: %v", round, results)
		}
		row.name = names[winner]
		row.version++
		rows, err := pool.QueryContext(ctx, "SELECT id,tenant_id,version,name FROM "+table+" WHERE deleted_at IS NULL ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		var got []account
		for rows.Next() {
			var a account
			if err := rows.Scan(&a.id, &a.tenant, &a.version, &a.name); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			got = append(got, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("round %d: stored %+v, want %+v", round, got, want)
		}
	}
}
