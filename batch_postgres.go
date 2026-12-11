package orm

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// insertPostgresBatch tags each generated ID with its input position in the same database command.
// Independent INSERT clauses let triggers and non-sequential defaults choose the keys on PostgreSQL 16.
func (t Table[M, K]) insertPostgresBatch(tx *gorm.DB, rows []M, ids []K) error {
	// Convert each quoted identifier to a GORM argument once for the entire batch.
	columns := make([]any, 0, len(t.layout.cols)-1)
	for _, c := range t.layout.cols {
		if c.name != t.key.name && c.behavior != generatedColumn {
			columns = append(columns, clause.Column{Name: c.name})
		}
	}
	// Limit both the number of writable CTEs and the extended protocol's bind parameters.
	size := min(128, 65535/max(1, len(columns)))
	if size == 0 {
		return fmt.Errorf("orm: too many insert columns on %s", t.layout.name)
	}
	for start := 0; start < len(rows); start += size {
		stop := min(start+size, len(rows))
		if err := t.insertPostgresChunk(tx, rows[start:stop], ids[start:stop], columns); err != nil {
			return err
		}
	}
	return nil
}

// insertPostgresChunk pairs each key with its source without assuming RETURNING row order.
func (t Table[M, K]) insertPostgresChunk(tx *gorm.DB, rows []M, ids []K, columns []any) error {
	insert := "INSERT INTO ? DEFAULT VALUES"
	if len(columns) > 0 {
		params := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
		insert = "INSERT INTO ? (" + params + ") VALUES (" + params + ")"
	}
	var sql strings.Builder
	// Estimate the SQL size from the two fragments repeated for each input.
	const cte = "r%d AS (%s RETURNING ? AS generated_id)"
	const selector = " SELECT %d, generated_id FROM r%d"
	const union = " UNION ALL "
	sql.Grow(len(rows) * (len(insert) + len(cte+", "+selector+union)))
	var table any = clause.Table{Name: t.layout.name}
	var key any = clause.Column{Name: t.key.name}
	args := make([]any, 0, len(rows)*(2+2*len(columns)))
	sql.WriteString("WITH ")
	for i := range rows {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, cte, i, insert)
		args = append(args, table)
		args = append(args, columns...)
		for _, c := range t.layout.cols {
			if c.name != t.key.name && c.behavior != generatedColumn {
				args = append(args, c.insertValue(&rows[i]))
			}
		}
		args = append(args, key)
	}
	for i := range rows {
		if i > 0 {
			sql.WriteString(union)
		}
		fmt.Fprintf(&sql, selector, i, i)
	}
	result, err := tx.Raw(sql.String(), args...).Rows()
	if err != nil {
		return err
	}
	defer result.Close()
	var count int
	for result.Next() {
		var index int
		var id K
		if err := result.Scan(&index, &id); err != nil {
			return err
		}
		ids[index] = id
		count++
	}
	if err := result.Err(); err != nil {
		return err
	}
	if count != len(rows) {
		return fmt.Errorf("orm: insert returned %d of %d keys", count, len(rows))
	}
	return nil
}
