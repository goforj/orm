package native

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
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
		return nil, errors.New("native: incompatible MySQL batch connection")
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
		return nil, errors.New("native: MySQL batch requires interpolation and must fit the driver packet limit")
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
func (q Query[T]) mysqlKeys(ctx context.Context, d DB, query string, rows []T) error {
	width := len(q.model.insertColumns())
	size := min(128, len(rows), max(1, 65535/width))
	args := make([]any, size*width)
	command := strings.Repeat(query+";", size)
	for group := range slices.Chunk(rows, size) {
		for i := range group {
			values := args[i*width : (i+1)*width]
			q.model.Values(&group[i], values)
			if err := q.validateValues(values); err != nil {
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
		return nil, errors.New("native: missing MySQL batch results")
	}
	ids, counts := result.AllLastInsertIds(), result.AllRowsAffected()
	if len(ids) != size || len(counts) != size {
		return nil, errors.New("native: incomplete MySQL batch results")
	}
	for i, id := range ids {
		if counts[i] != 1 || id == 0 {
			return nil, errors.New("native: missing MySQL generated row or key")
		}
	}
	return ids, nil
}
