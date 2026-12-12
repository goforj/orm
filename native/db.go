// Package native experiments with typed operations on database/sql without GORM.
package native

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"
)

// Dialect selects the placeholder, quoting and key retrieval rules.
type Dialect string

const (
	// SQLite uses RETURNING to distinguish a mapped key from rowid.
	SQLite Dialect = "sqlite"
	// Postgres uses numbered parameters.
	Postgres Dialect = "postgres"
	// MySQL uses LastInsertId on individual inserts.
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
	Dialect   Dialect
	Resolve   Resolver
	Table     func(shard, logical string) (string, error)
	Hooks     Hooks
	Observers []Observer
	Policy    Policy
}

// DB is a copyable session. A pinned session never resolves another pool.
type DB struct {
	prepared                 *statements
	cfg                      *Config
	frame                    *frame
	readOnly                 bool
	pool                     *sql.DB
	tx                       *sql.Tx
	shard                    string
	primary, pinned, invalid bool
}

// Open wraps caller-owned pools without changing their connection settings.
func Open(pool *sql.DB, config Config) DB {
	if config.Dialect != SQLite && config.Dialect != Postgres && config.Dialect != MySQL {
		panic("unknown dialect")
	}
	if pool == nil && config.Resolve == nil {
		panic("missing pool or resolver")
	}
	config.Observers = append([]Observer(nil), config.Observers...)
	return DB{cfg: &config, pool: pool}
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
	d.primary = true
	d.pinned = true
	return d
}

// pin resolves before any hook or SQL, including child reads on a graph.
func (d DB) pin(ctx context.Context, table string, write bool) (DB, error) {
	if err := ctx.Err(); err != nil {
		return d, err
	}
	if d.prepared != nil {
		d.prepared.mu.Lock()
		closed := d.prepared.items == nil
		d.prepared.mu.Unlock()
		if closed {
			return d, sql.ErrTxDone
		}
	}
	if d.invalid || write && d.readOnly || d.pinned && write && !d.primary {
		return d, errors.New("native: cannot reroute pinned session")
	}
	if d.pinned {
		return d, nil
	}
	d.primary = d.primary || write
	if d.cfg.Resolve != nil {
		p, err := d.cfg.Resolve(ctx, Route{table, d.shard, d.primary})
		if err != nil {
			return d, err
		}
		if p == nil {
			return d, errors.New("native: unresolved route")
		}
		d.pool = p
	}
	d.pinned = true
	return d, nil
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// conn preserves the transaction boundary across all execution paths.
func (d DB) conn() executor {
	if d.prepared != nil {
		return d.prepared
	}
	if d.tx != nil {
		return d.tx
	}
	return d.pool
}

var sequence atomic.Uint64

// writeTransaction routes multi-step model writes by their root before opening a transaction.
func (d DB) writeTransaction(ctx context.Context, table string, fn func(DB) error) error {
	pinned, err := d.pin(ctx, table, true)
	if err != nil {
		return err
	}
	return pinned.Transaction(ctx, fn)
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
		if err = fn(d); err != nil {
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
	name := "native_" + strconv.FormatUint(sequence.Add(1), 10)
	if _, err = d.tx.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return err
	}
	ok := false
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if !ok {
			if _, e := d.tx.ExecContext(clean, "ROLLBACK TO SAVEPOINT "+name); e != nil {
				err = errors.Join(err, e)
				return
			}
		}
		if _, e := d.tx.ExecContext(clean, "RELEASE SAVEPOINT "+name); e != nil {
			err = errors.Join(err, e)
		}
	}()
	if err = fn(d); err == nil {
		err = ctx.Err()
	}
	ok = err == nil
	return
}

// run encloses mutating hooks in the same transaction as their operation.
func (d DB) run(ctx context.Context, table, op string, write, atomic bool, fn func(context.Context, DB, *Event) error) (err error) {
	for f := d.frame; f != nil; f = f.parent {
		if f.table == table && f.op == op {
			return ErrRecursion
		}
	}
	h := d.cfg.Hooks
	event := Event{Route: Route{table, d.shard, write}, Operation: op}
	if len(d.cfg.Observers) > 0 {
		start := time.Now()
		for _, begin := range d.cfg.Observers {
			next, end := begin(ctx, event)
			ctx = next
			defer func() { end(event, time.Since(start), err == nil) }()
		}
	}
	if h.Observe != nil {
		start := time.Now()
		defer func() { h.Observe(event, time.Since(start), err) }()
	}
	if len(d.cfg.Observers) > 0 || h.Observe != nil {
		defer func() {
			if v := recover(); v != nil {
				err = errors.New("native: operation panicked")
				panic(v)
			}
		}()
	}
	d, err = d.pin(ctx, table, write)
	if err != nil {
		return err
	}
	work := func(tx DB) error {
		if h.Before != nil {
			if e := h.Before(ctx, tx.callback(event), event); e != nil {
				return e
			}
		}
		if e := fn(ctx, tx, &event); e != nil {
			return e
		}
		if h.After != nil {
			return h.After(ctx, tx.callback(event), event)
		}
		return nil
	}
	if write && (atomic || h.Before != nil || h.After != nil) {
		return d.Transaction(ctx, work)
	}
	return work(d)
}

var identifier = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")

// quote rejects expressions where the compiler expects a single identifier.
func (d DB) quote(s string) (string, error) {
	if !identifier.MatchString(s) {
		return "", fmt.Errorf("invalid identifier %q", s)
	}
	if d.cfg.Dialect == MySQL {
		return "\x60" + s + "\x60", nil
	}
	return "\"" + s + "\"", nil
}

// table resolves physical names for every operation, including child loads.
func (d DB) table(name string) (string, error) {
	if d.cfg.Table != nil {
		var err error
		name, err = d.cfg.Table(d.shard, name)
		if err != nil {
			return "", err
		}
	}
	return d.quote(name)
}

// param keeps numbered placeholders aligned with the argument slice.
func (d DB) param(i int) string {
	if d.cfg.Dialect == Postgres {
		return "$" + strconv.Itoa(i)
	}
	return "?"
}
