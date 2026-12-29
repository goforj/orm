package orm

import (
	"context"
	"database/sql"
	"hash/maphash"
	"sync"
	"time"
)

// mysqlStatements limits logical statements. database/sql can prepare each on multiple connections.
var mysqlStatements = readCache{
	items:  make(map[readKey]*readStatement),
	counts: make(map[*sql.DB]int),
	seed:   maphash.MakeSeed(),
}

const (
	maxReadStatements = 128
	maxPoolReads      = 16
	maxReadBytes      = 4096
	readIdle          = time.Minute
)

// readKey isolates resolved pools even when physical table names match.
type readKey struct {
	pool *sql.DB
	text string
}

// readCache shares a budget across sessions, including repeated Open calls on the same pool.
type readCache struct {
	mu        sync.Mutex
	items     map[readKey]*readStatement
	counts    map[*sql.DB]int
	seed      maphash.Seed
	recent    [256]uint64
	scheduled bool
}

// readStatement stays reserved while preparing or starting a cursor.
type readStatement struct {
	key    readKey
	failed bool
	stmt   *sql.Stmt
	users  int
	last   time.Time
}

// acquire avoids keeping single-use queries and never holds a lock during driver calls.
func (c *readCache) acquire(ctx context.Context, pool *sql.DB, text string) *readStatement {
	key := readKey{pool, text}
	c.mu.Lock()
	if entry := c.items[key]; entry != nil {
		if entry.stmt == nil || entry.failed {
			c.mu.Unlock()
			return nil
		}
		entry.users++
		c.mu.Unlock()
		return entry
	}
	if len(c.items) >= maxReadStatements || c.counts[pool] >= maxPoolReads {
		c.mu.Unlock()
		return nil
	}
	// A collision can only change admission. Reuse always matches the full pool and SQL.
	hash := maphash.Comparable(c.seed, key)
	slot := &c.recent[hash%uint64(len(c.recent))]
	hash |= 1 << 63
	if *slot != hash {
		*slot = hash
		c.mu.Unlock()
		return nil
	}
	*slot = 0
	entry := &readStatement{key: key, users: 1}
	c.items[key] = entry
	c.counts[pool]++
	c.mu.Unlock()

	// A driver panic must not permanently consume a slot.
	var stmt *sql.Stmt
	defer func() {
		if stmt == nil {
			c.mu.Lock()
			c.remove(key)
			c.mu.Unlock()
		}
	}()
	stmt, err := pool.PrepareContext(ctx, text)
	if err != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.stmt = stmt
	if !c.scheduled {
		c.scheduled = true
		time.AfterFunc(readIdle, c.sweep)
	}
	return entry
}

// remove returns an admission slot under the cache lock.
func (c *readCache) remove(key readKey) {
	delete(c.items, key)
	pool := key.pool
	c.counts[pool]--
	if c.counts[pool] == 0 {
		delete(c.counts, pool)
	}
}

// release ends the borrow after execution starts or finishes. database/sql holds the statement for open rows.
func (c *readCache) release(entry *readStatement, failed bool) {
	c.mu.Lock()
	entry.users--
	entry.failed = entry.failed || failed
	retire := entry.failed && entry.users == 0
	if retire {
		c.remove(entry.key)
	} else {
		entry.last = time.Now()
	}
	c.mu.Unlock()
	if retire {
		entry.stmt.Close()
	}
}

// query retires a failed statement without replaying the operation.
func (entry *readStatement) query(ctx context.Context, args []any) (*sql.Rows, error) {
	failed := true
	defer func() { mysqlStatements.release(entry, failed) }()
	rows, err := entry.stmt.QueryContext(ctx, args...)
	failed = err != nil
	return rows, err
}

// scan keeps an empty result eligible for reuse.
func (entry *readStatement) scan(ctx context.Context, args, dest []any) error {
	failed := true
	defer func() { mysqlStatements.release(entry, failed) }()
	err := scanPreparedRow(ctx, entry.stmt, args, dest...)
	failed = err != nil && err != sql.ErrNoRows
	return err
}

// sweep stops scheduling work once all idle pools have been released.
func (c *readCache) sweep() {
	c.expire(time.Now().Add(-readIdle))
	c.mu.Lock()
	c.scheduled = len(c.items) > 0
	if c.scheduled {
		time.AfterFunc(readIdle, c.sweep)
	}
	c.mu.Unlock()
}

// expire closes outside the lock so a slow driver cannot block unrelated pools.
func (c *readCache) expire(before time.Time) {
	var expired []*sql.Stmt
	c.mu.Lock()
	for key, entry := range c.items {
		if entry.users == 0 && entry.last.Before(before) {
			c.remove(key)
			expired = append(expired, entry.stmt)
		}
	}
	c.mu.Unlock()
	for _, stmt := range expired {
		stmt.Close()
	}
}

// automaticStatement leaves explicit scopes, transactions and statements without bindings alone.
func (d DB) automaticStatement(ctx context.Context, text string, args []any) *readStatement {
	if d.cfg.Dialect != MySQL || d.directStatements || d.tx != nil || d.prepared != nil || len(args) == 0 || len(text) > maxReadBytes || ctx.Err() != nil {
		return nil
	}
	return mysqlStatements.acquire(ctx, d.pool, text)
}

// WithoutAutomaticStatementReuse leaves MySQL statement preparation and PostgreSQL
// Boolean counts to the regular driver path. It preserves existing statements and explicit caches.
func (d DB) WithoutAutomaticStatementReuse() DB {
	d.directStatements = true
	return d
}

// executeChange shares the cache budget with reads and never retries an attempted mutation.
func (d DB) executeChange(ctx context.Context, text string, args ...any) (sql.Result, error) {
	entry := d.automaticStatement(ctx, text, args)
	if entry == nil {
		return d.execution().ExecContext(ctx, text, args...)
	}
	failed := true
	defer func() { mysqlStatements.release(entry, failed) }()
	result, err := entry.stmt.ExecContext(ctx, args...)
	failed = err != nil
	return result, err
}
