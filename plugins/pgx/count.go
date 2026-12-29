// Package pgx enables native PostgreSQL Boolean counts on pgx database/sql pools.
// Import it for side effects in place of github.com/jackc/pgx/v5/stdlib.
// Continue to open the "pgx" driver and use ordinary typed Eq filters.
package pgx

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm/internal/pgcount"
)

// init registers the adapter only in applications that opt in through the driver import.
func init() {
	pgcount.Registered.Store(&pgcount.Adapter{Driver: stdlib.GetDefaultDriver(), Count: count})
}

// count returns pre-submission connection failures to database/sql. Only the
// pool's query path can force a fresh connection when idle connections go stale.
func count(ctx context.Context, pool *sql.DB, query string, flag bool) (int64, error) {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	retry, err := executeCount(ctx, conn, query, flag, &n)
	if retry {
		err = pool.QueryRowContext(ctx, query, flag).Scan(&n)
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

// executeCount holds the same connection for inspection, execution and any bound
// fallback. A wrapper can change how arguments bind even on an ordinary pgx pool.
func executeCount(ctx context.Context, conn *sql.Conn, query string, flag bool, n *int64) (bool, error) {
	defer conn.Close()
	var handled bool
	err := conn.Raw(func(raw any) error {
		c, ok := raw.(*stdlib.Conn)
		if !ok {
			return nil
		}
		db := c.Conn()
		if db.IsClosed() {
			return driver.ErrBadConn
		}
		if !standardCodecs(db.TypeMap()) {
			return nil
		}
		plan := connectionPlan(db, query)
		if plan == nil {
			return nil
		}
		var err error
		handled, err = plan.execute(ctx, db, flag, n)
		if err != nil && pgconn.SafeToRetry(err) {
			return driver.ErrBadConn
		}
		return err
	})
	if err != nil || handled {
		return errors.Is(err, driver.ErrBadConn), err
	}
	row := conn.QueryRowContext(ctx, query, flag)
	if err := row.Err(); err != nil {
		return errors.Is(err, driver.ErrBadConn), err
	}
	return false, row.Scan(n)
}

// standardCodecs checks both directions on every call because an application can
// install new mappings after a connection has already served a count.
func standardCodecs(types *pgtype.Map) bool {
	input, _ := types.TypeForOID(pgtype.BoolOID)
	output, _ := types.TypeForOID(pgtype.Int8OID)
	_, plainInput := input.Codec.(pgtype.BoolCodec)
	_, plainOutput := output.Codec.(pgtype.Int8Codec)
	return plainInput && plainOutput
}

const (
	cacheKey          = "goforj.dev/orm/plugins/pgx/boolean-count"
	maxPlans          = 4
	statementsPerPlan = 3
)

// cache lives with the physical pgx connection. Conn.Raw serializes access to it.
type cache struct {
	plans map[string]*countPlan
	limit int
}

// countPlan keeps a bounded parameter description and two trusted SQL alternatives.
type countPlan struct {
	bound, positive, negative statement
	disabled, ready           bool
}

// statement uses a private name because pgx accepts both a prepared statement
// name and SQL as the first argument to QueryRow.
type statement struct {
	name, text string
}

// connectionPlan leaves explicit protocol choices and tracing to the configured driver.
func connectionPlan(db *pgx.Conn, query string) *countPlan {
	data := db.PgConn().CustomData()
	entry, exists := data[cacheKey]
	if !exists {
		cfg := db.Config()
		var state *cache
		limit := min(maxPlans, cfg.StatementCacheCapacity/statementsPerPlan)
		if cfg.DefaultQueryExecMode == pgx.QueryExecModeCacheStatement && limit > 0 && cfg.Tracer == nil {
			state = &cache{plans: make(map[string]*countPlan), limit: limit}
		}
		data[cacheKey] = state
		entry = state
	}
	state, _ := entry.(*cache)
	if state == nil {
		return nil
	}
	if plan := state.plans[query]; plan != nil {
		if plan.disabled {
			return nil
		}
		return plan
	}
	if len(state.plans) >= state.limit {
		return nil
	}
	prefix, ok := strings.CutSuffix(query, " = $1")
	if !ok {
		return nil
	}
	name := "goforj_" + rand.Text()
	plan := &countPlan{
		bound:    statement{name, query},
		positive: statement{name + "_t", prefix + " = TRUE"},
		negative: statement{name + "_f", prefix + " = FALSE"},
	}
	state.plans[query] = plan
	return plan
}

// execute checks the parameter type inferred by the server. Prepare reuses pgx's
// description until DeallocateAll clears it, including after a schema change.
func (p *countPlan) execute(ctx context.Context, db *pgx.Conn, flag bool, n *int64) (bool, error) {
	desc, err := db.Prepare(ctx, p.bound.name, p.bound.text)
	if err != nil {
		if duplicateName(err) {
			p.disabled = true
			return false, nil
		}
		return true, err
	}
	if len(desc.ParamOIDs) != 1 || desc.ParamOIDs[0] != pgtype.BoolOID {
		p.disabled = true
		if err := db.Deallocate(ctx, p.bound.name); err != nil {
			return true, err
		}
		return false, nil
	}
	// The first count uses the bound statement we just prepared. This avoids
	// an extra server round trip for a query that might only run once.
	if !p.ready {
		err = db.QueryRow(ctx, p.bound.name, flag).Scan(n)
		p.ready = err == nil
	} else {
		fixed := p.negative
		if flag {
			fixed = p.positive
		}
		if _, err = db.Prepare(ctx, fixed.name, fixed.text); err == nil {
			err = db.QueryRow(ctx, fixed.name).Scan(n)
		} else if duplicateName(err) {
			p.disabled = true
			return false, nil
		}
	}
	if err != nil && !db.IsClosed() {
		// Drop the stale description after a live migration. The next call can
		// infer the new type. Never retry a count that reached the server.
		var failure *pgconn.PgError
		if errors.As(err, &failure) && (failure.Code == "42883" || failure.Code == "0A000" || failure.Code == "26000") {
			p.disabled = true
			_ = db.Deallocate(ctx, p.bound.name)
		}
	}
	return true, err
}

// duplicateName lets a caller keep its statement without replaying any query.
// This check applies only to Prepare, before the count has run.
func duplicateName(err error) bool {
	var failure *pgconn.PgError
	return errors.As(err, &failure) && failure.Code == "42P05"
}
