package orm_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// identityDatabase keeps temporary records on one connection and uses nonconsecutive keys.
func identityDatabase(t testing.TB) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("ORM_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(1)
	if err := db.Exec("CREATE TEMPORARY TABLE entries (id BIGINT GENERATED ALWAYS AS IDENTITY (INCREMENT BY 3) PRIMARY KEY, value BIGINT NOT NULL CHECK (value >= 0))").Error; err != nil {
		t.Fatal(err)
	}
	return db
}

// BenchmarkPostgresIDs covers a partial chunk and a multi-chunk insert with a tail.
func BenchmarkPostgresIDs(b *testing.B) {
	for _, size := range []int{32, 257} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			db := identityDatabase(b)
			type entry struct{ ID, Value int64 }
			q := orm.Model(db, "entries", "id", func(r *entry) *int64 { return &r.ID })
			orm.Field(q, "value", func(r *entry) *int64 { return &r.Value })
			rows := make([]entry, size)
			b.ReportAllocs()
			for b.Loop() {
				for i := range rows {
					rows[i] = entry{Value: int64(i)}
				}
				if err := q.InsertMany(b.Context(), rows); err != nil {
					b.Fatal(err)
				}
				for i := range rows {
					if rows[i].ID == 0 {
						b.Fatal("missing ID", i)
					}
				}
			}
		})
	}
}

// batchIdentity checks that each custom scanner sees a fresh destination.
type batchIdentity int64

// Scan rejects stale keys so reusing a destination cannot leak the preceding record.
func (id *batchIdentity) Scan(value any) error {
	n, ok := value.(int64)
	if !ok || *id != 0 {
		return fmt.Errorf("unexpected identity %v after %d", value, *id)
	}
	*id = batchIdentity(n)
	return nil
}

// TestPostgresIdentityChunks checks a reused statement, a partial tail and rollback after two full chunks.
func TestPostgresIdentityChunks(t *testing.T) {
	db := identityDatabase(t)
	type entry struct {
		ID    batchIdentity
		Value int64
	}
	q := orm.Model(db, "entries", "id", func(r *entry) *batchIdentity { return &r.ID })
	orm.Field(q, "value", func(r *entry) *int64 { return &r.Value })
	ctx := t.Context()
	rows := make([]entry, 257)
	for i := range rows {
		rows[i].Value = int64(i)
	}
	rows[256].Value = -1
	if err := q.InsertMany(ctx, rows); err == nil {
		t.Fatal("expected constraint failure in final chunk")
	}
	for i, r := range rows {
		if r.ID != 0 {
			t.Fatal("published rolled back ID", i, r.ID)
		}
	}
	if count, err := q.Count(ctx); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	rows[256].Value = 256
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	saved, err := q.All(ctx)
	if err != nil || len(saved) != len(rows) {
		t.Fatal(len(saved), err)
	}
	for _, r := range saved {
		if r.Value < 0 || r.Value >= int64(len(rows)) || rows[r.Value] != r {
			t.Fatal("wrong identity", r)
		}
	}
}

// TestPostgresTriggerIDs checks that missing keys abort the batch and trigger-assigned keys keep their input positions.
func TestPostgresTriggerIDs(t *testing.T) {
	db := identityDatabase(t)
	if err := db.Exec(`CREATE FUNCTION pg_temp.choose_id() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		IF NEW.value = 0 THEN RETURN NULL; END IF;
		NEW.id := 1000 - NEW.value;
		RETURN NEW;
	END $$`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TRIGGER choose_id BEFORE INSERT ON entries FOR EACH ROW EXECUTE FUNCTION pg_temp.choose_id()").Error; err != nil {
		t.Fatal(err)
	}
	type entry struct{ ID, Value int64 }
	q := orm.Model(db, "entries", "id", func(r *entry) *int64 { return &r.ID })
	orm.Field(q, "value", func(r *entry) *int64 { return &r.Value })
	rows := make([]entry, 128)
	for i := range rows {
		rows[i].Value = int64(i + 1)
	}
	rows[64].Value = 0
	ctx := t.Context()
	if err := q.InsertMany(ctx, rows); err == nil || err.Error() != "orm: insert returned 127 of 128 keys" {
		t.Fatal(err)
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, row := range rows {
		if row.ID != 0 {
			t.Fatal("published a rolled back ID", row)
		}
	}
	rows[64].Value = 500
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID != 1000-row.Value {
			t.Fatal("wrong trigger ID", row)
		}
	}
}
