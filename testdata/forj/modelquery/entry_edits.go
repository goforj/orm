package history

import (
	"context"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// Relationships connects the unconstrained tag join while revisions use their database foreign key.
func (Entry) Relationships(r orm.Relationships) {
	r.ManyToMany(Tag{}, EntryTag{}.EntryID, EntryTag{}.TagID)
}

// EntryTitleUpdate leaves creation time untouched when an editor changes the title.
type EntryTitleUpdate struct{ Title string }

// editEntry treats omitted tags as unchanged and an explicit empty list as a request to clear them.
func editEntry(ctx context.Context, db *gorm.DB, entry Entry, title string, tags []int64) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		n, err := entry.Query(tx).WhereID(entry.ID).Update(ctx, EntryTitleUpdate{Title: title})
		if err != nil {
			return err
		}
		if n == 0 {
			// An unchanged title can report zero affected rows on MySQL.
			if _, err := entry.Query(tx).ByID(ctx, entry.ID); err != nil {
				return err
			}
		}
		revision := Revision{EntryID: entry.ID}
		if err := revision.Query(tx).Insert(ctx, &revision); err != nil {
			return err
		}
		if tags == nil {
			return nil
		}
		return entry.EditTags(tx).Replace(ctx, tags...)
	})
}
