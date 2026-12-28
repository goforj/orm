package orm

import (
	"fmt"
	"strings"
	"testing"
)

// TestInsertParameters checks bindings for each dialect across row and digit boundaries.
func TestInsertParameters(t *testing.T) {
	for _, dialect := range []Dialect{Postgres, MySQL, SQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			db := DB{cfg: &Config{Dialect: dialect}}
			table := db.quotedName("items")
			fields := []string{"name", "active", "owner"}
			suffix := ` RETURNING "id"`
			if dialect == MySQL {
				suffix = " ON DUPLICATE KEY UPDATE `active`=1"
			}
			got, err := db.insertSQL(table, fields, true, 34, suffix)
			if err != nil {
				t.Fatal(err)
			}
			var rows []string
			for i := 1; i <= 102; i += 3 {
				row := "(?,?,?)"
				if dialect == Postgres {
					row = fmt.Sprintf("($%d,$%d,$%d)", i, i+1, i+2)
				}
				rows = append(rows, row)
			}
			columns := `"name","active","owner"`
			if dialect == MySQL {
				columns = "`name`,`active`,`owner`"
			}
			want := "INSERT INTO " + table + " (" + columns + ") VALUES " + strings.Join(rows, ",") + suffix
			if got != want {
				t.Fatalf("got %s\nwant %s", got, want)
			}
		})
	}
}

// BenchmarkInsertParameters isolates SQL compilation from driver and commit costs.
func BenchmarkInsertParameters(b *testing.B) {
	for _, dialect := range []Dialect{Postgres, MySQL, SQLite} {
		db := DB{cfg: &Config{Dialect: dialect}}
		table := db.quotedName("items")
		fields := []string{"name", "active", "owner", "category"}
		for _, n := range []int{1, 128} {
			b.Run(fmt.Sprintf("%s/%d", dialect, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := db.insertSQL(table, fields, true, n, ""); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
