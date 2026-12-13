package orm_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TestImportSourceLock serializes writers for a shared feed without reordering the input.
func TestImportSourceLock(t *testing.T) {
	for _, d := range writeDialects(":memory:") {
		if d.Name() == "sqlite" {
			continue
		}
		t.Run(d.Name(), func(t *testing.T) {
			db, table := openImportTable(t, d)
			_, sources := openImportTable(t, d)
			ctx := t.Context()
			source := item{Name: "feed", Source: "catalog", Label: "feed"}
			if err := items(db, sources).Insert(ctx, &source); err != nil {
				t.Fatal(err)
			}
			on := orm.Conflict{Columns: []string{"source", "name"}, Update: []string{"revision"}}
			lock := clause.Locking{Strength: "UPDATE"}
			apply := func(ctx context.Context, id int64, rows []item) error {
				return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if _, err := items(tx.Clauses(lock), sources).ByID(ctx, id); err != nil {
						return err
					}
					return items(tx, table).UpsertMany(ctx, rows, on)
				})
			}
			a := item{Name: "a", Source: "feed", Label: "a", Revision: 1}
			b := item{Name: "b", Source: "feed", Label: "b", Revision: 1}
			if err := apply(ctx, source.ID+1, []item{a}); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal(err)
			}
			err := db.WithContext(ctx).Transaction(func(blocker *gorm.DB) error {
				if _, err := items(blocker.Clauses(lock), sources).ByID(ctx, source.ID); err != nil {
					return err
				}
				waiting, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
				if err := apply(waiting, source.ID, []item{a}); err == nil || !errors.Is(waiting.Err(), context.DeadlineExceeded) {
					t.Fatal(err, waiting.Err())
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			q := items(db, table)
			if n, err := q.Count(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if err := apply(ctx, source.ID, []item{a, b}); err != nil {
				t.Fatal(err)
			}
			a.Revision = 2
			later := a
			later.Revision = 3
			if err := apply(ctx, source.ID, []item{b, a, later}); err != nil {
				t.Fatal(err)
			}
			if err := apply(ctx, source.ID, []item{a, {Name: "other", Source: "feed", Label: "b"}}); err == nil {
				t.Fatal("accepted competing label")
			}
			got, err := q.OrderBy("name").All(ctx)
			if err != nil || len(got) != 2 || got[0].Revision != 3 || got[1].Revision != 1 {
				t.Fatal(got, err)
			}
		})
	}
}
