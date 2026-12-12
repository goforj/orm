package catalog

import "testing"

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
}
