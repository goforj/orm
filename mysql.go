package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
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
		values := args[:len(group)*width]
		trace := d.traceSQL(ctx, text, values)
		if _, err := d.tx.ExecContext(batch, text, values...); err != nil {
			trace.finish(err)
			return err
		}
		ids, err := mysqlIDs(result, len(group))
		// RowsAffected covers only the last insert. mysqlIDs verifies every statement.
		if trace != nil {
			trace.rows = int64(len(ids))
			trace.finish(err)
		}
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

type mysqlReadback uint8

const (
	mysqlIndividual mysqlReadback = iota
	mysqlPrivate
	mysqlShared
	mysqlReturning
)

// mysqlStrict checks the writer session because MySQL can store zero for a
// rejected NULL in a non-strict multi-row statement.
func mysqlStrict(mode string) bool {
	modes := strings.Split(mode, ",")
	return slices.Contains(modes, "STRICT_TRANS_TABLES") || slices.Contains(modes, "STRICT_ALL_TABLES")
}

// mysqlMayBindNull keeps plain scalar batches on the single-statement path.
// A pointer or custom encoder can produce NULL at bind time. Never invoke
// a stateful encoder to predict its result.
func mysqlMayBindNull(args []any) bool {
	for _, arg := range args {
		if _, custom := arg.(driver.Valuer); custom || nullValue(arg) || !driver.IsValue(arg) {
			return true
		}
	}
	return false
}

// mysqlNullableBatch pins the mode check and write to the same connection.
// A non-strict session needs one insert per row to reject invalid NULLs.
// Protect the whole group if the caller catches an error inside a transaction.
func mysqlNullableBatch[T any](ctx context.Context, d DB, model *Model[T], table, query string, args []any) error {
	width := len(model.insertColumns())
	run := func(tx DB) error {
		var mode string
		if err := tx.scanDirect(ctx, "SELECT @@SESSION.sql_mode", &mode); err != nil {
			return err
		}
		if mysqlStrict(mode) {
			return execBatch(ctx, tx, query, args, len(args)/width)
		}
		insert := func(writer DB) error { return insertSingles(ctx, model, writer, table, "", nil, args) }
		if d.tx != nil {
			return tx.nested(ctx, insert)
		}
		return insert(tx)
	}
	if d.tx != nil {
		return run(d)
	}
	return d.Transaction(ctx, run)
}

// mysqlBulkKey takes a metadata lock without reading a row. A real read can
// lock the empty index under SERIALIZABLE. A failed probe may have aborted
// the transaction, so only successful checks may select individual inserts.
func (d DB) mysqlBulkKey(ctx context.Context, table, key string) (mysqlReadback, error) {
	// Check privileges before touching the table. An INSERT-only account
	// can still use individual inserts without any metadata access.
	// MariaDB enables the versioned expression when it supports RETURNING.
	const session = `SELECT @@SESSION.sql_mode, 0 /*M!100500 + 1 */,
 COUNT(CASE WHEN PRIVILEGE_TYPE='SELECT' THEN 1 END)>0,
 COUNT(CASE WHEN PRIVILEGE_TYPE='TRIGGER' THEN 1 END)>0
 FROM information_schema.SCHEMA_PRIVILEGES
 WHERE BINARY REPLACE(TABLE_SCHEMA,CONCAT(CHAR(92),'_'),'_')=BINARY DATABASE() AND PRIVILEGE_TYPE IN ('SELECT','TRIGGER')
 AND LENGTH(CURRENT_USER())-LENGTH(REPLACE(CURRENT_USER(),'@',''))=1
 AND BINARY GRANTEE=BINARY CONCAT(QUOTE(SUBSTRING_INDEX(CURRENT_USER(),'@',1)),'@',QUOTE(SUBSTRING_INDEX(CURRENT_USER(),'@',-1)))`
	var mode string
	var returning, canRead, canInspectTriggers bool
	if err := d.scanDirect(ctx, session, &mode, &returning, &canRead, &canInspectTriggers); err != nil {
		return mysqlIndividual, err
	}
	if !mysqlStrict(mode) || !canRead {
		return mysqlIndividual, nil
	}
	// Retain the metadata lock until the insert completes. LIMIT 0 avoids
	// taking a shared gap lock even when the index is empty.
	rows, err := d.querySQL(ctx, d.tx, "SELECT "+key+" FROM "+table+" LIMIT 0")
	if err != nil {
		return mysqlIndividual, err
	}
	if err := rows.Close(); err != nil {
		return mysqlIndividual, err
	}
	var field, typ, null, index, extra string
	var def any
	err = d.scanDirect(ctx, "SHOW COLUMNS FROM "+table+" WHERE Field='"+strings.Trim(key, "`")+"'", &field, &typ, &null, &index, &def, &extra)
	if err != nil && err != sql.ErrNoRows {
		return mysqlIndividual, err
	}
	if field != strings.Trim(key, "`") || index != "PRI" || extra != "auto_increment" {
		return mysqlIndividual, nil
	}
	var name, ddl string
	if err := d.scanDirect(ctx, "SHOW CREATE TABLE "+table, &name, &ddl); err != nil {
		return mysqlIndividual, err
	}
	if !strings.Contains(ddl, ") ENGINE=InnoDB ") {
		return mysqlIndividual, nil
	}
	// Temporary tables have no triggers. On a shared table, an empty
	// trigger list is conclusive only when the writer can see the triggers.
	if strings.HasPrefix(ddl, "CREATE TEMPORARY TABLE ") {
		return mysqlPrivate, nil
	}
	if !canInspectTriggers {
		return mysqlIndividual, nil
	}
	triggers, err := d.querySQL(ctx, d.tx, "SHOW TRIGGERS WHERE `Table`='"+strings.Trim(table, "`")+"' AND `Event`='INSERT'")
	if err != nil {
		return mysqlIndividual, err
	}
	found := triggers.Next()
	if err := triggers.Close(); err != nil {
		return mysqlIndividual, err
	}
	if err := triggers.Err(); err != nil {
		return mysqlIndividual, err
	}
	if found {
		return mysqlIndividual, nil
	}
	if returning {
		return mysqlReturning, nil
	}
	return mysqlShared, nil
}

// mysqlReplayable keeps stateful encoders out of a possible second bind.
// A custom binding may hide a Valuer behind another pointer or an interface.
func mysqlReplayable(arg any) bool {
	if _, ok := arg.(driver.Valuer); ok {
		return false
	}
	if driver.IsValue(arg) {
		return true
	}
	t := reflect.TypeOf(arg)
	return t.Kind() != reflect.Pointer || (t.Elem().Kind() != reflect.Pointer && t.Elem().Kind() != reflect.Interface)
}

// mysqlInsertGroup confines an ambiguous readback to its own savepoint.
// Another transaction can commit between INSERT and SELECT under READ
// COMMITTED, even when the session default is REPEATABLE READ. Only retry
// after a successful rollback, with the same inputs and no record hooks.
func mysqlInsertGroup[T any](ctx context.Context, q Query[T], d DB, table, key string, group []T, args []any, mode mysqlReadback) error {
	if mode == mysqlPrivate {
		return mysqlInsertKeys(ctx, q, d, table, key, group, args)
	}
	if mode == mysqlReturning {
		text, err := insertInto(q.model, d, table, len(group), " RETURNING "+key)
		if err != nil {
			return err
		}
		result, err := d.querySQL(ctx, d.tx, text, args...)
		if err != nil {
			return err
		}
		// InnoDB allocates keys in input order, but a result set can arrive
		// in any order. Sort only the returned IDs, never the input records.
		ids := make([]int64, len(group))
		if err := batchResults(result, nil, func(id *int64) *int64 { return id }, ids); err != nil {
			return err
		}
		slices.Sort(ids)
		for i, id := range ids {
			*q.model.ID(&group[i]) = id
		}
		return nil
	}
	for _, arg := range args {
		if !mysqlReplayable(arg) {
			return insertSingles(ctx, q.model, d, table, "", group, args)
		}
	}
	err := d.nested(ctx, func(tx DB) error {
		return mysqlInsertKeys(ctx, q, tx, table, key, group, args)
	})
	if err == errExtraBatchKey {
		return insertSingles(ctx, q.model, d, table, "", group, args)
	}
	return err
}

// mysqlInsertKeys reads actual keys from this transaction's new rows.
// InnoDB assigns increasing keys to a simple VALUES insert, possibly with
// gaps. Include one extra result to detect any overlapping commit.
func mysqlInsertKeys[T any](ctx context.Context, q Query[T], d DB, table, key string, group []T, args []any) error {
	text, err := insertInto(q.model, d, table, len(group), "")
	if err != nil {
		return err
	}
	res, err := d.execSQL(ctx, d.tx.ExecContext, text, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != int64(len(group)) {
		return errors.New("orm: missing MySQL generated row")
	}
	first, err := res.LastInsertId()
	if err != nil {
		return err
	}
	lookup := "SELECT " + key + " FROM " + table + " WHERE " + key + ">=? ORDER BY " + key + " LIMIT " + strconv.Itoa(len(group)+1)
	result, err := d.querySQL(ctx, d.tx, lookup, first)
	if err != nil {
		return err
	}
	return batchResults(result, nil, q.model.ID, group)
}
