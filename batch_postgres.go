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
	var statement string
	for start := 0; start < len(rows); start += size {
		stop := min(start+size, len(rows))
		if start == 0 || stop-start != size {
			statement = postgresInsertSQL(stop-start, len(columns))
		}
		if err := t.insertPostgresChunk(tx, rows[start:stop], ids[start:stop], columns, statement); err != nil {
			return err
		}
	}
	return nil
}

// postgresInsertSQL shares the statement across full chunks of the same batch.
func postgresInsertSQL(size, width int) string {
	insert := "INSERT INTO ? DEFAULT VALUES"
	if width > 0 {
		params := strings.TrimSuffix(strings.Repeat("?,", width), ",")
		insert = "INSERT INTO ? (" + params + ") VALUES (" + params + ")"
	}
	var sql strings.Builder
	// Estimate the SQL size from the two fragments repeated for each input.
	const cte = "r%d AS (%s RETURNING ? AS generated_id)"
	const selector = " SELECT %d, generated_id FROM r%d"
	const union = " UNION ALL "
	sql.Grow(size * (len(insert) + len(cte+", "+selector+union)))
	sql.WriteString("WITH ")
	// Box the repeated fragment once for the variadic formatter.
	var fragment any = insert
	for i := range size {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, cte, i, fragment)
	}
	for i := range size {
		if i > 0 {
			sql.WriteString(union)
		}
		fmt.Fprintf(&sql, selector, i, i)
	}
	return sql.String()
}

// insertPostgresChunk pairs each key with its source without assuming RETURNING row order.
func (t Table[M, K]) insertPostgresChunk(tx *gorm.DB, rows []M, ids []K, columns []any, statement string) error {
	var table any = clause.Table{Name: t.layout.name}
	var key any = clause.Column{Name: t.key.name}
	args := make([]any, 0, len(rows)*(2+2*len(columns)))
	for i := range rows {
		args = append(args, table)
		args = append(args, columns...)
		for _, c := range t.layout.cols {
			if c.name != t.key.name && c.behavior != generatedColumn {
				args = append(args, c.insertValue(&rows[i]))
			}
		}
		args = append(args, key)
	}
	result, err := tx.Raw(statement, args...).Rows()
	if err != nil {
		return err
	}
	defer result.Close()
	var count, index int
	var id, zero K
	for result.Next() {
		// A custom scanner must see a fresh value even when the storage is reused.
		id = zero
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
