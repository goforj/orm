package benchmarks

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// BenchmarkRawAs measures the latest check for each monitor. Raw is the
// manual-scan control with the same transaction boundary as RawAs.
func BenchmarkRawAs(b *testing.B) {
	const query = `WITH ranked AS (
    SELECT monitor_id, id AS check_id,
           ROW_NUMBER() OVER (PARTITION BY monitor_id ORDER BY id DESC) AS pos
    FROM checks
    WHERE monitor_id <= ?
)
SELECT check_id, monitor_id FROM ranked WHERE pos = 1 ORDER BY monitor_id`

	type latest struct {
		MonitorID int64
		CheckID   int64
	}

	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			tx := writeFixture(b, d)
			db := nativeSession(tx)
			text := query
			if d.Name() == "postgres" {
				text = strings.Replace(query, "?", "$1", 1)
			}
			for _, size := range []int{1, 32, seedRows} {
				for _, api := range []string{"sql", "gorm", "raw", "rawas"} {
					b.Run(fmt.Sprintf("%d/%s", size, api), func(b *testing.B) {
						ctx := b.Context()
						read := func() ([]latest, error) {
							var result []latest
							switch api {
							case "rawas":
								return db.RawAs[latest](ctx, text, size)
							case "gorm":
								err := tx.WithContext(ctx).Raw(query, size).Scan(&result).Error
								return result, err
							}
							scan := func(rows *sql.Rows) error {
								for rows.Next() {
									result = append(result, latest{})
									row := &result[len(result)-1]
									if err := rows.Scan(&row.CheckID, &row.MonitorID); err != nil {
										return err
									}
								}
								return rows.Err()
							}
							if api == "raw" {
								err := db.Raw(ctx, text, scan, size)
								return result, err
							}
							rows, err := tx.Statement.ConnPool.QueryContext(ctx, text, size)
							if err != nil {
								return nil, err
							}
							defer rows.Close()
							err = scan(rows)
							return result, err
						}
						rows, err := read()
						if err != nil || len(rows) != size {
							b.Fatalf("got %d rows, want %d, error %v", len(rows), size, err)
						}
						for i, row := range rows {
							id := int64(i + 1)
							if row.MonitorID != id || row.CheckID != id+(checksPerMonitor-1)*seedRows {
								b.Fatalf("row %d: %+v", i, row)
							}
						}
						b.ReportAllocs()
						for b.Loop() {
							if _, err := read(); err != nil {
								b.Fatal(err)
							}
						}
					})
				}
			}
		})
	}
}
