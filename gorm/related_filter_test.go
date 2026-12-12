package orm

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestCorrelatedNames verifies that a generated alias never hides the owner in the subquery.
func TestCorrelatedNames(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, statement := range []string{"CREATE TABLE orm_related(id INTEGER PRIMARY KEY, parent_id INTEGER)", "INSERT INTO orm_related VALUES (1,NULL),(2,1),(3,1)"} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	link := relationLink{local: "id", remote: "parent_id"}
	for _, owner := range []string{"orm_related", "main.orm_related"} {
		for _, target := range []string{"orm_related", "(SELECT * FROM orm_related)"} {
			child := link.correlate(db, relationTable(db, target, ""), owner, "")
			var n int
			if err := db.Table(owner).Select("(?)", child.rows.Select("COUNT(*)")).Where("id=1").Row().Scan(&n); err != nil || n != 2 {
				t.Fatal(owner, target, n, err)
			}
		}
	}
}
