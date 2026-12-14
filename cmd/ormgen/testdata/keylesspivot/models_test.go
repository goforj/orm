package pivot

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestMembership preserves duplicate cleanup, endpoint validation and unrelated owners on a keyless bridge.
func TestMembership(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_KEYLESS_PIVOT_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	ctx := t.Context()
	for _, stmt := range []string{
		"INSERT INTO owners VALUES(1),(2)",
		"INSERT INTO tags VALUES(10),(20)",
		"INSERT INTO links VALUES('a',1,10),('b',1,10),('c',2,10)",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	owner := Owner{ID: 1}
	if err := owner.EditTags(db).Attach(ctx, 10, 20, 20); err != nil {
		t.Fatal(err)
	}
	if n, err := (Link{}).Query(db).Filter(Link{}.Columns().OwnerID.Eq(1)).Count(ctx); err != nil || n != 3 {
		t.Fatal("existing duplicates or deduplicated insert", n, err)
	}
	cols := Link{}.Columns()
	row, err := (Link{}).Query(db).Filter(cols.OwnerID.Eq(1), cols.TagID.Eq(20)).First(ctx)
	if err != nil || row.Note != "" {
		t.Fatal("empty payload", row, err)
	}
	loaded, err := owner.Query(db).WithTags().ByID(ctx, 1)
	if err != nil || len(loaded.Tags) != 3 {
		t.Fatal("bridge multiplicity", loaded, err)
	}
	if err := owner.EditTags(db).Replace(ctx, 20, 999); !errors.Is(err, orm.ErrScope) {
		t.Fatal("missing target", err)
	}
	if n, err := (Link{}).Query(db).Filter(Link{}.Columns().OwnerID.Eq(1)).Count(ctx); err != nil || n != 3 {
		t.Fatal("failed replacement changed rows", n, err)
	}
	if err := owner.EditTags(db).Detach(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if n, err := (Link{}).Query(db).Filter(Link{}.Columns().OwnerID.Eq(1)).Count(ctx); err != nil || n != 1 {
		t.Fatal("duplicate detach", n, err)
	}
	if err := owner.EditTags(db).Replace(ctx, 10); err != nil {
		t.Fatal(err)
	}
	loaded, err = owner.Query(db).WithTags().ByID(ctx, 1)
	if err != nil || len(loaded.Tags) != 1 || loaded.Tags[0].ID != 10 {
		t.Fatal("replacement", loaded, err)
	}
	if err := owner.EditTags(db).Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := (Link{}).Query(db).Count(ctx); err != nil || n != 1 {
		t.Fatal("other owner's membership changed", n, err)
	}
	if got, err := (Link{}).Query(db).First(ctx); err != nil || got.OwnerID != 2 || got.TagID != 10 || got.Note != "c" {
		t.Fatal("other owner", got, err)
	}
	if err := (Owner{ID: 999}).EditTags(db).Attach(ctx, 10); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing owner", err)
	}
}
