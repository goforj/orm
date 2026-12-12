package native

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
)

type batchResult struct{ ids, counts []int64 }

// AllLastInsertIds models the driver's per-statement keys.
func (r batchResult) AllLastInsertIds() []int64 { return r.ids }

// AllRowsAffected models the driver's per-statement write counts.
func (r batchResult) AllRowsAffected() []int64 { return r.counts }

// TestMySQLIDs rejects ambiguous results even when the last key looks valid.
func TestMySQLIDs(t *testing.T) {
	for _, r := range []mysqlResult{
		nil,
		batchResult{[]int64{7}, []int64{1, 1}},
		batchResult{[]int64{3, 7}, []int64{1}},
		batchResult{[]int64{0, 7}, []int64{1, 1}},
		batchResult{[]int64{3, 7}, []int64{0, 1}},
		batchResult{[]int64{3, 7}, []int64{2, 1}},
	} {
		if ids, err := mysqlIDs(r, 2); err == nil || ids != nil {
			t.Fatalf("accepted %+v", r)
		}
	}
}

type batchConnector struct {
	driver.Connector
	conn driver.Conn
	err  error
}

// Connect supplies a failing or incomplete driver without a server.
func (c batchConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, c.err }

type incompleteConn struct {
	driver.Conn
	closed bool
}

// Close records whether a rejected connection was returned to its owner.
func (c *incompleteConn) Close() error { c.closed = true; return nil }

// TestMySQLBatchConnector checks connection failures before the pool can accept a write.
func TestMySQLBatchConnector(t *testing.T) {
	failure := errors.New("dial failed")
	if _, err := MySQLBatchConnector(batchConnector{err: failure}).Connect(t.Context()); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	conn := &incompleteConn{}
	if _, err := MySQLBatchConnector(batchConnector{conn: conn}).Connect(t.Context()); err == nil || !conn.closed {
		t.Fatalf("connection closed %v, error %v", conn.closed, err)
	}
}
