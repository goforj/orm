// Package orm provides typed model queries and relationships over database/sql.
package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Dialect selects the placeholder, quoting and key retrieval rules.
type Dialect string

const (
	// SQLite reads generated keys with RETURNING.
	SQLite Dialect = "sqlite"
	// Postgres uses numbered parameters.
	Postgres Dialect = "postgres"
	// MySQL reads generated keys from insert results or a verified batch lookup.
	MySQL Dialect = "mysql"
)

// Route describes a logical database before a connection is chosen.
type Route struct {
	Table, Shard string
	Write        bool
}

// Resolver chooses a pool once per graph or transaction. An explicit transaction has no root table.
type Resolver func(context.Context, Route) (*sql.DB, error)

// Event carries operation metadata without bound values.
type Event struct {
	Route
	Operation string
	Rows      int64
}

// Hooks allows policy enforcement and transactional side effects. Observe also sees failures.
type Hooks struct {
	Before  func(context.Context, DB, Event) error
	After   func(context.Context, DB, Event) error
	Observe func(Event, time.Duration, error)
}

// Config is copied at open. Table maps logical names to trusted physical tables within one shard.
type Config struct {
	Encryption  Encryption
	Compression Compression
	Dialect     Dialect
	Resolve     Resolver
	Table       func(shard, logical string) (string, error)
	Hooks       Hooks
	Observers   []Observer
	Logger      *Logger
	Policy      Policy
}

// sessionState keeps configuration and bounded SQL templates in one allocation per Open.
type sessionState struct {
	config   Config
	mappings tablePlans
}

// DB is a copyable session. A pinned session never resolves another pool.
type DB struct {
	prepared                        *statements
	mappings                        *tablePlans
	cfg                             *Config
	frame                           *frame
	pool                            *sql.DB
	tx                              *sql.Tx
	scope                           *txScope
	shard                           string
	primary, pinned, invalid, debug bool
	readOnly, directStatements      bool
}

// Open wraps caller-owned pools without changing their connection settings.
// MySQL sessions can reuse statements for repeated parameterized model reads, single-row inserts, updates and deletes.
// Use WithoutAutomaticStatementReuse to leave preparation to the driver.
func Open(pool *sql.DB, config Config) DB {
	if config.Dialect != SQLite && config.Dialect != Postgres && config.Dialect != MySQL {
		panic("unknown dialect")
	}
	if pool == nil && config.Resolve == nil {
		panic("missing pool or resolver")
	}
	if config.Logger != nil {
		logger := *config.Logger
		config.Logger = &logger
	}
	config.Observers = append([]Observer(nil), config.Observers...)
	state := &sessionState{config: config}
	return DB{cfg: &state.config, pool: pool, mappings: &state.mappings}
}

// Query binds a generated model or SQL query group to this session.
// Use the value type, as in db.Query[Monitor](), including inside a transaction.
func (d DB) Query[M interface{ Query(DB) Q }, Q interface{ queryOwner(*M) }]() Q {
	var model M
	return model.Query(d)
}

// Shard selects an application-defined partition before resolving a connection.
func (d DB) Shard(key string) DB {
	if d.pinned && d.shard != key {
		d.invalid = true
	}
	d.shard = key
	return d
}

// Primary forces a consistent read on the writer.
func (d DB) Primary() DB {
	if d.pinned && !d.primary {
		d.invalid = true
	}
	d.primary = true
	return d
}

// BindTx borrows an existing writer transaction. Its caller retains ownership.
func (d DB) BindTx(tx *sql.Tx) DB {
	if tx == nil || d.pinned {
		panic("invalid borrowed transaction")
	}
	d.tx = tx
	d.scope = &txScope{borrowed: tx}
	d.primary = true
	d.pinned = true
	return d
}

// pin resolves before any hook or SQL, including child reads on a graph.
func (d DB) pin(ctx context.Context, table string, write bool) (DB, error) {
	err := d.pinRoute(ctx, table, write)
	return d, err
}

// pinRoute resolves one execution's private session before callbacks and SQL.
func (d *DB) pinRoute(ctx context.Context, table string, write bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.prepared != nil && d.prepared.closed.Load() {
		return sql.ErrTxDone
	}
	if d.invalid || write && d.readOnly || d.pinned && write && !d.primary {
		return errors.New("orm: cannot reroute pinned session")
	}
	if d.pinned {
		return nil
	}
	d.primary = d.primary || write
	if d.cfg.Resolve != nil {
		p, err := d.cfg.Resolve(ctx, Route{table, d.shard, d.primary})
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("orm: unresolved route")
		}
		d.pool = p
	}
	d.pinned = true
	return nil
}

type executor interface {
	PrepareContext(context.Context, string) (*sql.Stmt, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// execution keeps synchronous dispatch unboxed when a resolver selects another pool.
func (d DB) execution() preparedConn {
	var owner executor = d.pool
	if d.tx != nil {
		owner = d.tx
	}
	var cache *statements
	if d.prepared != nil && d.prepared.tx == d.tx {
		cache = d.prepared
	}
	return preparedConn{owner, cache}
}

// conn preserves the transaction boundary across all execution paths.
func (d DB) conn() executor {
	c := d.execution()
	if c.cache != nil {
		if c.cache.conn.executor == c.executor {
			return &c.cache.conn
		}
		// A resolver may select another pool for this graph.
		return &preparedConn{c.executor, c.cache}
	}
	return c.executor
}

var sequence atomic.Uint64

// writeTransaction routes multi-step model writes by their root before opening a transaction.
func (d DB) writeTransaction(ctx context.Context, table string, opts *sql.TxOptions, fn func(DB) error) error {
	pinned, err := d.pin(ctx, table, true)
	if err != nil {
		return err
	}
	return pinned.TransactionWith(ctx, opts, fn)
}

// Transaction isolates nested failures with savepoints and never retries caller code.
func (d DB) Transaction(ctx context.Context, fn func(DB) error) error {
	return d.TransactionWith(ctx, nil, fn)
}

// TransactionWith applies database/sql options only when opening a top-level transaction.
func (d DB) TransactionWith(ctx context.Context, opts *sql.TxOptions, fn func(DB) error) error {
	if d.tx != nil && opts != nil {
		return errors.New("cannot change transaction options in a savepoint")
	}
	if fn == nil {
		return errors.New("orm: missing transaction callback")
	}
	d, err := d.pin(ctx, "", !d.readOnly)
	if err != nil {
		return err
	}
	if d.tx == nil {
		tx, err := d.pool.BeginTx(ctx, opts)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		d.tx = tx
		d.readOnly = opts != nil && opts.ReadOnly
		if err = d.scoped(fn); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return tx.Commit()
	}
	return d.nested(ctx, fn)
}

// nested keeps cleanup possible if the operation context is canceled.
func (d DB) nested(ctx context.Context, fn func(DB) error) (err error) {
	if err := d.scope.enter(); err != nil {
		return err
	}
	defer d.scope.leave()
	name := "native_" + strconv.FormatUint(sequence.Add(1), 10)
	if _, err = d.execSQL(ctx, d.tx.ExecContext, "SAVEPOINT "+name); err != nil {
		return err
	}
	ok := false
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if !ok {
			if _, e := d.execSQL(clean, d.tx.ExecContext, "ROLLBACK TO SAVEPOINT "+name); e != nil {
				err = errors.Join(err, e)
				return
			}
		}
		if _, e := d.execSQL(clean, d.tx.ExecContext, "RELEASE SAVEPOINT "+name); e != nil {
			err = errors.Join(err, e)
		}
	}()
	if err = d.scoped(fn); err == nil {
		err = ctx.Err()
	}
	ok = err == nil
	return
}

// operationState keeps a single argument private to one synchronous operation.
// Only the event is visible to hooks and observers, always as a value copy.
type operationState struct {
	event Event
	arg   [1]any
}

// operationStates releases both metadata and application values on every exit.
var operationStates = sync.Pool{New: func() any { return new(operationState) }}

// run encloses mutating hooks in the same transaction as their operation.
func (d DB) run(ctx context.Context, table, op string, write, atomic bool, fn func(context.Context, DB, *Event) error) error {
	return d.runBound(ctx, table, op, write, atomic, nil, fn)
}

// runBound supplies argument storage only to a private query copy. Reusable
// scopes and the immutable argument slices of typed conditions stay untouched.
func (d DB) runBound(ctx context.Context, table, op string, write, atomic bool, single *equalityFilter, fn func(context.Context, DB, *Event) error) error {
	for f := d.frame; f != nil; f = f.parent {
		if f.table == table && f.op == op {
			return ErrRecursion
		}
	}
	state := operationStates.Get().(*operationState)
	defer func() {
		*state = operationState{}
		operationStates.Put(state)
	}()
	if single != nil && single.present() && single.args == nil {
		state.arg[0] = single.value
		single.args = &state.arg
	}
	event := &state.event
	*event = Event{Route: Route{table, d.shard, write}, Operation: op}
	if len(d.cfg.Observers) == 0 && d.cfg.Hooks.Observe == nil {
		return d.execute(ctx, event, atomic, fn)
	}
	return d.runObserved(ctx, event, atomic, fn)
}

// runObserved confines deferred error and panic tracking to sessions with observers.
func (d DB) runObserved(ctx context.Context, event *Event, atomic bool, fn func(context.Context, DB, *Event) error) (err error) {
	h := d.cfg.Hooks
	if len(d.cfg.Observers) > 0 {
		start := time.Now()
		for _, begin := range d.cfg.Observers {
			next, end := begin(ctx, *event)
			ctx = next
			// A later observer can panic during setup or teardown, outside the query itself.
			defer func() {
				v := recover()
				end(*event, time.Since(start), v == nil && err == nil)
				if v != nil {
					panic(v)
				}
			}()
		}
	}
	if h.Observe != nil {
		start := time.Now()
		defer func() { h.Observe(*event, time.Since(start), err) }()
		defer func() {
			if v := recover(); v != nil {
				err = errors.New("orm: operation panicked")
				panic(v)
			}
		}()
	}
	return d.execute(ctx, event, atomic, fn)
}

// execute pins the private session owned by runBound or runObserved before invoking callbacks.
func (d *DB) execute(ctx context.Context, event *Event, atomic bool, fn func(context.Context, DB, *Event) error) error {
	h := d.cfg.Hooks
	if err := d.pinRoute(ctx, event.Table, event.Write); err != nil {
		return err
	}
	if d.tx == nil && !atomic && h.Before == nil && h.After == nil {
		return fn(ctx, *d, event)
	}
	return d.executeScoped(ctx, event, atomic, h, fn)
}

// executeScoped keeps hook and transaction state out of ordinary synchronous calls.
func (d DB) executeScoped(ctx context.Context, event *Event, atomic bool, h Hooks, fn func(context.Context, DB, *Event) error) error {
	work := func(tx DB) error {
		if h.Before != nil {
			if e := h.Before(ctx, tx.callback(*event), *event); e != nil {
				return e
			}
		}
		if e := fn(ctx, tx, event); e != nil {
			return e
		}
		if h.After != nil {
			return h.After(ctx, tx.callback(*event), *event)
		}
		return nil
	}
	if event.Write && (atomic || h.Before != nil || h.After != nil) {
		return d.Transaction(ctx, work)
	}
	if d.tx != nil {
		if err := d.scope.enter(); err != nil {
			return err
		}
		defer d.scope.leave()
		return d.scoped(work)
	}
	return work(d)
}

// validIdentifier accepts the same portable ASCII names across all three engines.
func validIdentifier(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return len(s) > 0
}

// writeIdentifier appends validated names directly to avoid allocating each quoted column.
func (d DB) writeIdentifier(b *strings.Builder, name string) error {
	if !validIdentifier(name) {
		return fmt.Errorf("invalid identifier %q", name)
	}
	d.writeQuotedIdentifier(b, name)
	return nil
}

// writeQuotedIdentifier appends names already checked at the statement boundary.
func (d DB) writeQuotedIdentifier(b *strings.Builder, name string) {
	delim := byte('"')
	if d.cfg.Dialect == MySQL {
		delim = '`'
	}
	b.WriteByte(delim)
	b.WriteString(name)
	b.WriteByte(delim)
}

// quote rejects expressions where the compiler expects a single identifier.
func (d DB) quote(s string) (string, error) {
	var b strings.Builder
	b.Grow(len(s) + 2)
	err := d.writeIdentifier(&b, s)
	return b.String(), err
}

// tableName resolves and validates physical names before statement construction.
func (d DB) tableName(name string) (string, error) {
	if d.cfg.Table != nil {
		var err error
		name, err = d.cfg.Table(d.shard, name)
		if err != nil {
			return "", err
		}
	}
	if !validIdentifier(name) {
		return "", fmt.Errorf("invalid identifier %q", name)
	}
	return name, nil
}

// table resolves physical names for every operation, including child loads.
func (d DB) table(name string) (string, error) {
	name, err := d.tableName(name)
	if err != nil {
		return "", err
	}
	return d.quotedName(name), nil
}

// quotedName lets short validated names stay on the stack when consumed immediately.
func (d DB) quotedName(name string) string {
	if d.cfg.Dialect == MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// param keeps numbered placeholders aligned with the argument slice.
func (d DB) param(i int) string {
	if d.cfg.Dialect == Postgres {
		return "$" + strconv.Itoa(i)
	}
	return "?"
}
