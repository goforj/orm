package integration_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/catalog"
)

// markers makes provider order visible in raw SQL without depending on a particular algorithm.
type markers struct{}

// Compress marks the inner payload.
func (markers) Compress(b []byte) ([]byte, error) { return append([]byte("C"), b...), nil }

// Decompress detects a missing or out-of-order transformation.
func (markers) Decompress(b []byte) ([]byte, error) { return unmark(b, 'C') }

// Encrypt simulates a provider that can reject one row of a batch.
func (markers) Encrypt(b []byte) ([]byte, error) {
	if string(b) == "reject" {
		return nil, errors.New("provider failed")
	}
	return append([]byte("E"), b...), nil
}

// Decrypt checks the outer payload.
func (markers) Decrypt(b []byte) ([]byte, error) { return unmark(b, 'E') }

// unmark rejects unexpected data so plaintext cannot pass as a successful round trip.
func unmark(b []byte, marker byte) ([]byte, error) {
	if len(b) == 0 || b[0] != marker {
		return nil, errors.New("invalid marker")
	}
	return b[1:], nil
}

// TestFieldStorage checks the physical representation independently of generated scans.
func TestFieldStorage(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		blob := "BLOB"
		if dialect == orm.Postgres {
			blob = "BYTEA"
		}
		if _, err := pool.Exec("CREATE TEMPORARY TABLE documents (id " + generatedKey(dialect) + ",slug VARCHAR(64) UNIQUE NOT NULL,notes TEXT,secret TEXT NOT NULL,body " + blob + ")"); err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		db := orm.Open(pool, orm.Config{Dialect: dialect, Compression: markers{}, Encryption: markers{}})
		q := db.Query[catalog.Document]().Query
		c := catalog.Documents()
		row := catalog.Document{Slug: "one", Notes: new("memo"), Secret: "value", Body: []byte{0, 255}}
		if err := q.Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		var notes, secret string
		var body []byte
		if err := pool.QueryRow("SELECT notes,secret,body FROM documents WHERE slug='one'").Scan(&notes, &secret, &body); err != nil {
			t.Fatal(err)
		}
		if notes != base64.StdEncoding.EncodeToString([]byte("Cmemo")) || secret != base64.StdEncoding.EncodeToString([]byte("Evalue")) || !bytes.Equal(body, []byte{'E', 'C', 0, 255}) {
			t.Fatal("unexpected physical values")
		}
		got, err := q.ByID(ctx, row.ID)
		if err != nil || !reflect.DeepEqual(got, row) {
			t.Fatalf("read %#v: %v", got, err)
		}
		row.Body = []byte{}
		row.Notes = nil
		if err := q.Save(ctx, &row); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Filter(c.ID.Eq(row.ID)).Update(ctx, c.Secret.Set("changed")); err != nil {
			t.Fatal(err)
		}
		row.Secret = "changed"
		if err := q.Each(ctx, func(d catalog.Document) error {
			if !reflect.DeepEqual(d, row) {
				t.Fatalf("stream %#v", d)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		values, err := c.Secret.From(q).All(ctx)
		if err != nil || !reflect.DeepEqual(values, []string{"changed"}) {
			t.Fatalf("values %v: %v", values, err)
		}
		type summary struct{ Secret string }
		result, err := q.Report[summary]().First(ctx)
		if err != nil || result.Secret != "changed" {
			t.Fatalf("projection %v: %v", result, err)
		}
		if count, err := q.Filter(c.Notes.IsNull()).Count(ctx); err != nil || count != 1 {
			t.Fatalf("NULL predicate %d: %v", count, err)
		}
		if _, err := c.Secret.Upper().From(q).All(ctx); err == nil {
			t.Fatal("computed on stored bytes")
		}
		if _, err := c.Secret.From(q).Distinct(ctx); err == nil {
			t.Fatal("distinct on stored bytes")
		}
		if _, err := q.GroupBy(c.Secret).Count(ctx); err == nil {
			t.Fatal("grouped stored bytes")
		}
		if _, err := q.Filter(c.Slug.InQuery(q, c.Secret)).All(ctx); err == nil {
			t.Fatal("encoded membership")
		}
		if _, err := q.Filter(c.ID.Eq(row.ID)).Select(c.Secret).Update(ctx, catalog.Document{Secret: "selected"}); err != nil {
			t.Fatal(err)
		}
		if got, err := q.ByID(ctx, row.ID); err != nil || got.Secret != "selected" || got.Slug != row.Slug {
			t.Fatalf("selected update %#v: %v", got, err)
		}
		if _, err := q.Filter(c.Secret.Eq("changed")).All(ctx); err == nil {
			t.Fatal("compared stored bytes")
		}
		if _, err := q.Where("secret = ?", "changed").All(ctx); err == nil {
			t.Fatal("compared stored bytes by name")
		}
		if _, err := q.Sort(c.Secret.Asc()).All(ctx); err == nil {
			t.Fatal("ordered stored bytes")
		}
		if _, err := (catalog.Document{}).Query(orm.Open(pool, orm.Config{Dialect: dialect})).All(ctx); err == nil {
			t.Fatal("missing provider")
		}
		if err := q.InsertMany(ctx, []catalog.Document{{Slug: "revert"}, {Slug: "bad", Secret: "reject"}}); err == nil {
			t.Fatal("accepted failed batch")
		}
		if n, err := q.Count(ctx); err != nil || n != 1 {
			t.Fatalf("partial batch: %d %v", n, err)
		}
		rows := []catalog.Document{{Slug: "two"}, {Slug: "three"}}
		if err := q.InsertMany(ctx, rows); err != nil {
			t.Fatal(err)
		}
		if err := q.Upsert(ctx, []catalog.Document{{Slug: "two", Secret: "merged"}}, orm.Conflict{Columns: []string{"slug"}, Update: []string{"secret"}}); err != nil {
			t.Fatal(err)
		}
		found, err := q.FindOrCreate(ctx, catalog.Document{Slug: "two"}, "slug")
		if err != nil || found.Secret != "merged" || found.Body != nil {
			t.Fatalf("conflict %#v: %v", found, err)
		}
		if _, err := pool.Exec("UPDATE documents SET secret='AAAA' WHERE slug='two'"); err != nil {
			t.Fatal(err)
		}
		if _, err := q.All(ctx); err == nil {
			t.Fatal("accepted invalid payload")
		}
	})
}

// hookRecord checks that codecs never replace values visible to application callbacks.
type hookRecord struct {
	ID   int64
	Name string
}

// Fields lets the test simulate an app that has not regenerated its mappings.
func (m hookRecord) Fields(f orm.Fields) { f.Field(m.Name).Encrypt() }

// BeforeSave prepares the value that must reach the provider.
func (r *hookRecord) BeforeSave(context.Context, orm.DB) error {
	r.Name += "!"
	return nil
}

// AfterSave checks the logical value before the transaction commits.
func (r *hookRecord) AfterSave(context.Context, orm.DB) error {
	if r.Name != "test!" {
		return errors.New("encoded value in AfterSave")
	}
	return nil
}

// AfterFind checks the value before callers receive the model.
func (r *hookRecord) AfterFind(context.Context, orm.DB) error {
	if r.Name != "test!" {
		return errors.New("encoded value in AfterFind")
	}
	return nil
}

// TestFieldStorageHooks verifies stale mapping detection and a field-specific provider.
func TestFieldStorageHooks(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE records(id INTEGER PRIMARY KEY,name TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	m := orm.Model[hookRecord]{
		Name:    "records",
		Columns: []string{"id", "name"},
		ID:      func(r *hookRecord) *int64 { return &r.ID },
		Bind:    func(r *hookRecord, d []any) { d[0], d[1] = &r.ID, &r.Name },
		Values:  func(r *hookRecord, d []any) { d[0] = r.Name },
	}
	row := hookRecord{Name: "test"}
	if err := m.Query(db).Insert(ctx, &row); err == nil {
		t.Fatal("stale mapping accepted")
	}
	m.Storage = map[string]orm.FieldStorage{"name": orm.FieldStorage{}.Encrypt(markers{})}
	got, err := m.Query(db).InsertReturning(ctx, row)
	if err != nil || got.Name != "test!" {
		t.Fatalf("returning %#v: %v", got, err)
	}
	var stored string
	if err := pool.QueryRow("SELECT name FROM records").Scan(&stored); err != nil || stored != base64.StdEncoding.EncodeToString([]byte("Etest!")) {
		t.Fatalf("stored %q: %v", stored, err)
	}
}
