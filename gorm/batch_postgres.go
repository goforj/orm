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
	// Only the temporary expression arguments are shared. Each callback sees its own bound values.
	args := make([]any, 0, min(size, len(rows))*(2+2*len(columns)))
	var statement string
	for start := 0; start < len(rows); start += size {
		stop := min(start+size, len(rows))
		if start == 0 || stop-start != size {
			statement = postgresInsertSQL(stop-start, len(columns))
		}
		if err := t.insertPostgresChunk(tx, rows[start:stop], ids[start:stop], columns, args[:0], statement); err != nil {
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
	const cte = "r%d AS (%s RETURNING ?)"
	const selector = "(TABLE r%d)"
	const keys = " SELECT n - 1, id FROM unnest(ARRAY["
	const ordinality = "]) WITH ORDINALITY AS keys(id, n) WHERE id IS NOT NULL"
	// Short unions avoid the array setup cost. Larger unions spend more time planning each branch.
	const small = 32
	const branch = " SELECT %d, * FROM r%d"
	const union = " UNION ALL "
	resultSize := len(keys+ordinality) + size*len(selector+",")
	if size <= small {
		resultSize = size * len(branch+union)
	}
	sql.Grow(size*(len(insert)+len(cte+", ")) + resultSize)
	sql.WriteString("WITH ")
	// Box the repeated fragment once for the variadic formatter.
	var fragment any = insert
	for i := range size {
		if i > 0 {
			sql.WriteString(", ")
		}
		fmt.Fprintf(&sql, cte, i, fragment)
	}
	if size <= small {
		for i := range size {
			if i > 0 {
				sql.WriteString(union)
			}
			fmt.Fprintf(&sql, branch, i, i)
		}
		return sql.String()
	}
	// A suppressed INSERT yields NULL. Keep its position until after ordinality is assigned.
	sql.WriteString(keys)
	for i := range size {
		if i > 0 {
			sql.WriteByte(',')
		}
		fmt.Fprintf(&sql, selector, i)
	}
	sql.WriteString(ordinality)
	return sql.String()
}

// insertPostgresChunk pairs each key with its source without assuming RETURNING row order.
func (t Table[M, K]) insertPostgresChunk(tx *gorm.DB, rows []M, ids []K, columns, args []any, statement string) error {
	var table any = clause.Table{Name: t.layout.name}
	var key any = clause.Column{Name: t.key.name}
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
	// Reserve space before GORM expands identifiers and numbered parameters.
	query := tx.Raw("")
	extra := len(t.layout.name) + len(t.key.name) + 2
	for _, column := range t.layout.cols {
		extra += len(column.name) + 4
	}
	query.Statement.SQL.Grow(len(statement) + len(rows)*extra)
	query.Statement.Vars = make([]any, 0, len(rows)*len(columns))
	clause.Expr{SQL: statement, Vars: args}.Build(query.Statement)
	result, err := query.Rows()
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
