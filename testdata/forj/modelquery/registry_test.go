package history

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"testing"
	"time"

	"example.com/ormdemo/internal/resources/database"
	"github.com/goforj/orm"
	"gorm.io/gorm"
)

//go:embed schema.sql
var schema string

// TestScopedHistory binds a filtered root and its eager load to the registry transaction.
func TestScopedHistory(t *testing.T) {
	ctx := t.Context()
	registry := database.NewIsolatedSQLiteConnections(t.TempDir(), "history")
	t.Cleanup(func() {
		if err := registry.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	db, err := registry.For(ctx).Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range strings.Split(schema, ";") {
		if strings.TrimSpace(q) != "" {
			if err := db.Exec(q).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Exec("INSERT INTO entries (id,title) VALUES (1,'selected'),(2,'other')").Error; err != nil {
		t.Fatal(err)
	}
	stop := errors.New("rollback history")
	err = registry.Transaction(ctx, func(ctx context.Context) error {
		tx, err := registry.For(ctx).Default()
		if err != nil {
			return err
		}
		stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		for _, rev := range []Revision{{EntryID: 1, ReviewedAt: &stamp}, {EntryID: 1}} {
			if err := (Revision{}).Query(tx).Insert(ctx, &rev); err != nil {
				return err
			}
		}
		got, err := (Entry{}).Query(tx.Where("entries.title = ?", "selected")).WithRevisions().All(ctx)
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].ID != 1 || got[0].CreatedAt.IsZero() || len(got[0].Revisions) != 2 || got[0].Revisions[0].ReviewedAt == nil || !got[0].Revisions[0].ReviewedAt.Equal(stamp) || got[0].Revisions[1].ReviewedAt != nil {
			t.Fatalf("unexpected transaction read: %+v", got)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	rows, err := (Revision{}).Query(db).All(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("revisions after rollback: %+v, %v", rows, err)
	}
	checkEntryEdits(t, db)
}

// checkEntryEdits verifies that rejected membership changes roll back both the edit and its revision.
func checkEntryEdits(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO tags VALUES (1,'prod'),(2,'urgent'),(3,'ops')",
		"INSERT INTO entry_tags VALUES (1,1),(1,2),(1,3),(2,1)",
		"INSERT INTO revisions (entry_id,reviewed_at) VALUES (1,'2026-01-01'),(1,'2026-01-01'),(1,NULL)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	entry := Entry{ID: 1}
	matched := entry.WithTags().Where("name IN ?", []string{"prod", "urgent"})
	scope := entry.Query(db).WhereHas(matched)
	page, total, err := scope.WithTags().OrderBy("id").Limit(1).AllWithCount(ctx)
	if err != nil || total != 2 || len(page) != 1 || len(page[0].Tags) != 3 {
		t.Fatal(page, total, err)
	}
	last, err := orm.RelatedMax[*int64](ctx, scope.WhereIDs([]int64{page[0].ID}), entry.WithRevisions(), "id")
	if err != nil || last[1] == nil || *last[1] != 3 {
		t.Fatal(last, err)
	}
	reviewed := entry.WithRevisions().Where("reviewed_at IS NOT NULL").OrderByDesc("reviewed_at").OrderByDesc("id").Limit(1)
	row, err := scope.With(reviewed).ByID(ctx, 1)
	if err != nil || len(row.Revisions) != 1 || row.Revisions[0].ID != 2 {
		t.Fatal(row, err)
	}
	if err := editEntry(ctx, db, Entry{ID: 999}, "missing", nil); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	if err := editEntry(ctx, db, entry, "rejected", []int64{999}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	row, err = entry.Query(db).WithTags().WithRevisions().ByID(ctx, 1)
	if err != nil || row.Title != "selected" || len(row.Revisions) != 3 || len(row.Tags) != 3 {
		t.Fatal(row, err)
	}
	for i, tc := range []struct {
		tags []int64
		want int
	}{{nil, 3}, {[]int64{2, 2}, 1}, {[]int64{}, 0}} {
		if err := editEntry(ctx, db, entry, "edited", tc.tags); err != nil {
			t.Fatal(err)
		}
		row, err = entry.Query(db).WithTags().WithRevisions().ByID(ctx, 1)
		if err != nil || row.Title != "edited" || len(row.Tags) != tc.want || len(row.Revisions) != 4+i || !row.CreatedAt.Equal(page[0].CreatedAt) {
			t.Fatal(row, err)
		}
	}
}
