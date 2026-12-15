package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MySQLBatchConnector preserves per-statement results for exact inserts on an opt-in pool.
// Pass a go-sql-driver/mysql connector configured with multiStatements and interpolateParams.
// Use a dedicated writer pool because those settings apply to all commands on the connection.
func MySQLBatchConnector(c driver.Connector) driver.Connector {
	return mysqlConnector{c}
}

type mysqlConnector struct{ driver.Connector }
type mysqlDriver struct{ driver.Driver }

// Driver marks pools whose connections can return a key for every statement.
func (c mysqlConnector) Driver() driver.Driver { return mysqlDriver{c.Connector.Driver()} }

// mysqlSession preserves the driver's conversion, cancellation and pool lifecycle contracts.
type mysqlSession interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.NamedValueChecker
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// Connect rejects incompatible connections before any write can start.
func (c mysqlConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	raw, ok := conn.(mysqlSession)
	if !ok {
		conn.Close()
		return nil, errors.New("orm: incompatible MySQL batch connection")
	}
	return mysqlConn{raw}, nil
}

type mysqlConn struct{ mysqlSession }
type mysqlResultKey struct{}
type mysqlResult interface {
	AllLastInsertIds() []int64
	AllRowsAffected() []int64
}

// ExecContext captures the driver's result before database/sql hides all but the last ID.
func (c mysqlConn) ExecContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Result, error) {
	out, _ := ctx.Value(mysqlResultKey{}).(*mysqlResult)
	result, err := c.mysqlSession.ExecContext(ctx, text, args)
	if out == nil {
		return result, err
	}
	if err == driver.ErrSkip {
		return nil, errors.New("orm: MySQL batch requires interpolation and must fit the driver packet limit")
	}
	if err != nil {
		return nil, err
	}
	*out, _ = result.(mysqlResult)
	return result, nil
}

// mysqlBatches checks the resolved writer instead of assuming every shard uses the same connector.
func (d DB) mysqlBatches() bool {
	if d.cfg.Dialect != MySQL || d.pool == nil {
		return false
	}
	_, ok := d.pool.Driver().(mysqlDriver)
	return ok
}

// mysqlKeys sends one insert per input in bounded commands on the active transaction.
// The driver handles every value. Only generated SQL is repeated.
func mysqlKeys[T any](ctx context.Context, q Query[T], d DB, query string, rows []T) error {
	width := len(q.model.insertColumns())
	size := min(128, len(rows), max(1, 65535/width))
	args := make([]any, size*width)
	command := strings.Repeat(query+";", size)
	for group := range slices.Chunk(rows, size) {
		for i := range group {
			values := args[i*width : (i+1)*width]
			q.model.Values(&group[i], values)
			if err := validateValues(q, values); err != nil {
				return err
			}
		}
		var result mysqlResult
		batch := context.WithValue(ctx, mysqlResultKey{}, &result)
		text := command[:len(group)*(len(query)+1)-1]
		if _, err := d.tx.ExecContext(batch, text, args[:len(group)*width]...); err != nil {
			return err
		}
		ids, err := mysqlIDs(result, len(group))
		if err != nil {
			return err
		}
		for i, id := range ids {
			*q.model.ID(&group[i]) = id
		}
	}
	return nil
}

// mysqlIDs requires one confirmed insert per input before assigning any keys.
func mysqlIDs(result mysqlResult, size int) ([]int64, error) {
	if result == nil {
		return nil, errors.New("orm: missing MySQL batch results")
	}
	ids, counts := result.AllLastInsertIds(), result.AllRowsAffected()
	if len(ids) != size || len(counts) != size {
		return nil, errors.New("orm: incomplete MySQL batch results")
	}
	for i, id := range ids {
		if counts[i] != 1 || id == 0 {
			return nil, errors.New("orm: missing MySQL generated row or key")
		}
	}
	return ids, nil
}

type mysqlLookup struct {
	col  int
	size int
}

// mysqlBulkKey checks whether a direct grant makes INSERT triggers visible.
// Merely seeing an empty trigger list is insufficient on restricted accounts.
func (d DB) mysqlBulkKey(ctx context.Context, table, key string, columns []string) (mysqlLookup, bool) {
	// Open the physical table before looking up metadata so DDL cannot change
	// the correlation key or install a trigger during this transaction.
	rows, err := d.tx.QueryContext(ctx, "SELECT * FROM "+table+" LIMIT 0")
	if err != nil {
		return mysqlLookup{}, false
	}
	if err = rows.Close(); err != nil {
		return mysqlLookup{}, false
	}
	var name, ddl string
	if d.tx.QueryRowContext(ctx, "SHOW CREATE TABLE "+table).Scan(&name, &ddl) != nil {
		return mysqlLookup{}, false
	}
	if !strings.Contains(ddl, ") ENGINE=InnoDB ") {
		return mysqlLookup{}, false
	}
	fields, err := d.tx.QueryContext(ctx, "SHOW FULL COLUMNS FROM "+table)
	if err != nil {
		return mysqlLookup{}, false
	}
	defer fields.Close()
	lookup := mysqlLookup{col: -1}
	generated := false
	for fields.Next() {
		var field, typ, null, index, extra string
		var def any
		var collation *string
		var privileges, comment string
		if fields.Scan(&field, &typ, &collation, &null, &index, &def, &extra, &privileges, &comment) != nil {
			return mysqlLookup{}, false
		}
		if field == strings.Trim(key, "`") {
			generated = index == "PRI" && extra == "auto_increment"
		}
		if index == "UNI" && strings.HasPrefix(typ, "varchar(") && extra == "" && collation != nil && strings.HasPrefix(*collation, "utf8mb4_") {
			if col := slices.Index(columns, field); col >= 0 {
				size, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(typ, "varchar("), ")"))
				if err == nil && size > 0 {
					lookup = mysqlLookup{col, size}
				}
			}
		}
	}
	if fields.Err() != nil || !generated {
		return mysqlLookup{}, false
	}
	// Temporary tables cannot have triggers or concurrent writers.
	if strings.HasPrefix(ddl, "CREATE TEMPORARY TABLE ") {
		return mysqlLookup{col: -1}, true
	}
	if lookup.col < 0 {
		return mysqlLookup{}, false
	}
	const grants = `SELECT @@character_set_client='utf8mb4' AND @@character_set_connection='utf8mb4'
 AND COALESCE(@@character_set_results,'utf8mb4') IN ('utf8mb4','binary')
 AND EXISTS(SELECT 1 FROM information_schema.SCHEMA_PRIVILEGES
 WHERE BINARY REPLACE(TABLE_SCHEMA,CONCAT(CHAR(92),'_'),'_')=BINARY DATABASE() AND PRIVILEGE_TYPE='TRIGGER'
 AND LENGTH(CURRENT_USER())-LENGTH(REPLACE(CURRENT_USER(),'@',''))=1
 AND BINARY GRANTEE=BINARY CONCAT(QUOTE(SUBSTRING_INDEX(CURRENT_USER(),'@',1)),'@',QUOTE(SUBSTRING_INDEX(CURRENT_USER(),'@',-1))))`
	var visible bool
	if d.tx.QueryRowContext(ctx, grants).Scan(&visible) != nil || !visible {
		return mysqlLookup{}, false
	}
	triggers, err := d.tx.QueryContext(ctx, "SHOW TRIGGERS WHERE `Table`='"+strings.Trim(table, "`")+"' AND `Event`='INSERT'")
	if err != nil {
		return mysqlLookup{}, false
	}
	defer triggers.Close()
	return lookup, !triggers.Next() && triggers.Err() == nil
}

// mysqlInsertGroup reads actual keys using a unique input column or the private
// table's new suffix. No assumption is made about the auto-increment step.
func mysqlInsertGroup[T any](ctx context.Context, q Query[T], d DB, table, key string, group []T, args []any, plan mysqlLookup) error {
	col := plan.col
	var index map[any]int
	lookup := "SELECT " + key + " FROM " + table + " WHERE " + key + ">=? ORDER BY " + key
	var keys []any
	if col >= 0 {
		width := len(q.model.insertColumns())
		index = batchIndex(args, col, width)
		if _, text := args[col].(string); index == nil || !text {
			return singleKeys(ctx, q, d, table, "", group, args)
		}
		name, err := d.quote(q.model.insertColumns()[col])
		if err != nil {
			return err
		}
		// Read current versions without requiring UPDATE privileges or
		// including a deleted predecessor from an older transaction snapshot.
		lookup = "SELECT " + key + "," + name + " FROM " + table + " WHERE " + name + " IN (" + strings.Repeat("?,", len(group)-1) + "?) LOCK IN SHARE MODE"
		keys = make([]any, 0, len(group))
		for i := range group {
			value := args[i*width+col].(string)
			if !utf8.ValidString(value) || utf8.RuneCountInString(value) > plan.size {
				return singleKeys(ctx, q, d, table, "", group, args)
			}
			keys = append(keys, value)
		}
	}
	text, err := insertInto(q.model, d, table, len(group), "")
	if err != nil {
		return err
	}
	res, err := d.tx.ExecContext(ctx, text, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != int64(len(group)) {
		return errors.New("orm: missing MySQL generated row")
	}
	if col < 0 {
		first, err := res.LastInsertId()
		if err != nil {
			return err
		}
		keys = []any{first}
	}
	result, err := d.tx.QueryContext(ctx, lookup, keys...)
	if err != nil {
		return err
	}
	return batchResults(result, index, q.model.ID, group)
}
