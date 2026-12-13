package benchmarks

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// importRow holds the widest fixture without changing the model between runs.
type importRow struct {
	ID     int64
	Values [16]int64
}

// BenchmarkImportWidth tracks callback allocation across map capacity boundaries.
func BenchmarkImportWidth(b *testing.B) {
	const n = 128
	for _, d := range databaseDialects() {
		id := map[string]string{"sqlite": "INTEGER PRIMARY KEY", "postgres": "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY", "mysql": "BIGINT AUTO_INCREMENT PRIMARY KEY"}[d.Name()]
		for _, width := range []int{2, 8, 16} {
			b.Run(fmt.Sprintf("%s/%d", d.Name(), width), func(b *testing.B) {
				tx := writeFixture(b, d)
				q := orm.Model(tx, "widechecks", "id", func(r *importRow) *int64 { return &r.ID })
				cols := []string{"id " + id}
				for i := 0; i < width; i++ {
					name := fmt.Sprintf("v%d", i)
					orm.Field(q, name, func(r *importRow) *int64 { return &r.Values[i] })
					cols = append(cols, name+" BIGINT NOT NULL")
				}
				if err := tx.Exec("CREATE TEMPORARY TABLE widechecks (" + strings.Join(cols, ",") + ")").Error; err != nil {
					b.Fatal(err)
				}
				if d.Name() == "mysql" {
					b.Cleanup(func() { tx.Exec("DROP TEMPORARY TABLE widechecks") })
				}
				rows := make([]importRow, n)
				for i := range rows {
					for j := range rows[i].Values {
						rows[i].Values[j] = int64(i + j + 1)
					}
				}

				if err := tx.SavePoint("sample").Error; err != nil {
					b.Fatal(err)
				}
				if err := q.InsertManyWithoutIDs(b.Context(), rows); err != nil {
					b.Fatal(err)
				}
				var count, total int64
				if err := tx.Raw(fmt.Sprintf("SELECT COUNT(*),SUM(v%d) FROM widechecks", width-1)).Row().Scan(&count, &total); err != nil || count != int64(n) || total != int64(n*(n-1)/2+width*n) {
					b.Fatalf("imported %d rows with sum %d, error %v", count, total, err)
				}
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					if err := tx.RollbackTo("sample").Error; err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
					if err := q.InsertManyWithoutIDs(b.Context(), rows); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// TestWideBatch checks that the initial column count never limits callback-added bindings.
func TestWideBatch(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			tx := writeFixture(t, d)
			if d.Name() == "mysql" {
				t.Cleanup(func() { tx.Exec("DROP TEMPORARY TABLE readings") })
			}
			cols := []string{"extra BIGINT NOT NULL"}
			q := orm.Model(tx, "readings", "id", func(r *importRow) *int64 { return &r.ID })
			for i := range 8 {
				name := fmt.Sprint("v", i)
				orm.Field(q, name, func(r *importRow) *int64 { return &r.Values[i] })
				cols = append(cols, name+" BIGINT NOT NULL")
			}
			if err := tx.Exec("CREATE TEMPORARY TABLE readings (" + strings.Join(cols, ",") + ")").Error; err != nil {
				t.Fatal(err)
			}
			if err := tx.Callback().Create().Before("gorm:create").Register("test:extra", func(db *gorm.DB) {
				values := *db.Statement.Dest.(*[]map[string]any)
				for i, row := range values {
					row["extra"] = i + 1
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := q.InsertManyWithoutIDs(t.Context(), make([]importRow, 129)); err != nil {
				t.Fatal(err)
			}
			var total int64
			if err := tx.Raw("SELECT SUM(extra) FROM readings").Row().Scan(&total); err != nil || total != 128*129/2+1 {
				t.Fatal(total, err)
			}
		})
	}
}
