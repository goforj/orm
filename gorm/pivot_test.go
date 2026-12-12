package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// TestPivotBatches checks that a failure after the first insert batch restores the old membership.
func TestPivotBatches(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, stmt := range []string{
		"CREATE TABLE devices(id INTEGER PRIMARY KEY)",
		"CREATE TABLE tags(id INTEGER PRIMARY KEY)",
		"CREATE TABLE links(id INTEGER PRIMARY KEY,device_id INTEGER NOT NULL,tag_id INTEGER NOT NULL CHECK(tag_id<>280))",
		"INSERT INTO devices VALUES (1)",
		"WITH RECURSIVE ids(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM ids WHERE i<302) INSERT INTO tags SELECT i FROM ids",
		"INSERT INTO links VALUES(1,1,302)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	type tagID int64
	var ids []tagID
	for i := tagID(1); i <= 300; i++ {
		ids = append(ids, i)
	}
	p := orm.JoinMembership[int64, tagID](db, 1, "devices", "id", "tags", "id", "links", "device_id", "tag_id")
	ctx := t.Context()
	if err := p.Replace(ctx, ids...); err == nil {
		t.Fatal("expected join constraint failure")
	}
	var rows []tagID
	if err := db.Table("links").Pluck("tag_id", &rows).Error; err != nil || len(rows) != 1 || rows[0] != 302 {
		t.Fatal(rows, err)
	}
	ids[279] = 301
	if err := p.Attach(ctx, ids...); err != nil {
		t.Fatal(err)
	}
	if err := p.Detach(ctx, ids...); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Table("links").Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := p.Clear(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
