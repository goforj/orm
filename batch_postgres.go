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
	columns := make([]clause.Column, 0, len(t.layout.cols)-1)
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
func (t Table[M, K]) insertPostgresChunk(tx *gorm.DB, rows []M, ids []K, columns []clause.Column) error {
	insert := "INSERT INTO ? DEFAULT VALUES"
	if len(columns) > 0 {
		params := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
		insert = "INSERT INTO ? (" + params + ") VALUES (" + params + ")"
	}
	var sql strings.Builder
	args := make([]any, 0, len(rows)*(2+2*len(columns)))
	sql.WriteString("WITH ")
	for i := range rows {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, "r%d AS (%s RETURNING ? AS generated_id)", i, insert)
		args = append(args, clause.Table{Name: t.layout.name})
		for _, c := range columns {
			args = append(args, c)
		}
		for _, c := range t.layout.cols {
			if c.name != t.key.name && c.behavior != generatedColumn {
				args = append(args, c.insertValue(&rows[i]))
			}
		}
		args = append(args, clause.Column{Name: t.key.name})
	}
	for i := range rows {
		if i > 0 {
			sql.WriteString(" UNION ALL ")
		}
		fmt.Fprintf(&sql, " SELECT %d, generated_id FROM r%d", i, i)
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
