package catalog

import (
	"github.com/goforj/orm/gorm"
	"testing"
)

// TestRoles verifies that each selector uses its own column for filtering and loading.
func TestRoles(t *testing.T) {
	db := openCatalog(t)
	ctx := t.Context()
	for _, q := range []string{
		"INSERT INTO " + (User{}).TableName() + " (id) VALUES (1),(2)",
		"INSERT INTO " + (Device{}).TableName() + " (id,created_by,reviewer_id) VALUES (3,1,2),(4,2,NULL)",
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	d := Device{}
	q := d.Query(db).WithCreator().WithReviewer()
	rows, err := q.WhereHas(d.WithReviewer().Where("id = ?", 2)).All(ctx)
	if err != nil || len(rows) != 1 || rows[0].Creator == nil || rows[0].Creator.ID != 1 || rows[0].Reviewer == nil || rows[0].Reviewer.ID != 2 {
		t.Fatal(rows, err)
	}
	rows, err = q.WhereMissing(d.WithReviewer()).All(ctx)
	if err != nil || len(rows) != 1 || rows[0].Creator == nil || rows[0].Creator.ID != 2 || rows[0].Reviewer != nil {
		t.Fatal(rows, err)
	}

	type roles struct {
		Reviewers          int64
		ID                 int64
		HasCreator         bool
		First, Last, Total *int64
		Mean               *float64
	}
	reviewer := d.WithReviewer()
	result, err := orm.ProjectWith[roles](ctx, d.Query(db).OrderBy("id"),
		d.WithCreator().Exists("HasCreator"), reviewer.Count("Reviewers"), reviewer.Sum("id", "Total"),
		reviewer.Min("id", "First"), reviewer.Max("id", "Last"), reviewer.Avg("id", "Mean"))
	if err != nil || len(result) != 2 || result[1] != (roles{ID: 4, HasCreator: true}) {
		t.Fatal(result, err)
	}
	full := result[0]
	if full.ID != 3 || full.Reviewers != 1 || !full.HasCreator || full.First == nil || *full.First != 2 || full.Last == nil || *full.Last != 2 || full.Total == nil || *full.Total != 2 || full.Mean == nil || *full.Mean != 2 {
		t.Fatal(result)
	}
}
