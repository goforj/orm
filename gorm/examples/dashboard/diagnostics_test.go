package dashboard_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goforj/orm/gorm/examples/dashboard"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkDiagnostics observes the statements issued by a model read, including its preloads.
func checkDiagnostics(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	db = db.Session(&gorm.Session{})
	db.Config.TranslateError = true
	const secret = "customer's private monitor"
	if err := db.Exec("CREATE UNIQUE INDEX one_monitor_per_owner ON monitors(owner_id)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO users VALUES (?,?)", 1, "Test Owner").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO monitors (id,name,owner_id) VALUES (?,?,?)", 1, secret, 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO checks VALUES (?,?,?)", 1, 1, "sensitive status").Error; err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&output, nil))
	if err := dashboard.LogModelReads(db, log, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// Inject latency only on the child read to prove the warning identifies the slow preload.
	if err := db.Callback().Row().After("dashboard:read_timer").Before("gorm:row").Register("test:slow_checks", func(tx *gorm.DB) {
		if tx.Statement.Table == "checks" {
			time.Sleep(8 * time.Millisecond)
		}
	}); err != nil {
		t.Fatal(err)
	}
	query := uptime.Monitor{}.Query(db)
	rows, err := query.Where("name = ?", secret).WithChecks().All(ctx)
	if err != nil || len(rows) != 1 || len(rows[0].Checks) != 1 {
		t.Fatal(rows, err)
	}
	if strings.Contains(output.String(), "customer") || strings.Contains(output.String(), "sensitive status") {
		t.Fatal("bound values reached diagnostics")
	}
	decoder := json.NewDecoder(&output)
	for _, table := range []string{"monitors", "checks"} {
		var entry struct {
			SQL, Level string
			Duration   int64
		}
		if err := decoder.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(entry.SQL, table) || entry.Duration <= 0 {
			t.Fatal(entry)
		}
		if table == "checks" && (entry.Level != "WARN" || entry.Duration < int64(8*time.Millisecond)) {
			t.Fatal(entry)
		}
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected extra query")
	}
	if _, err := query.ByID(ctx, 2); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing row", err)
	}
	owner := int64(1)
	err = query.Insert(ctx, &uptime.Monitor{Name: secret, OwnerID: &owner})
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatal("duplicate key", err)
	}
	output.Reset()
	if _, err := query.Where("missing_column = ?", secret).All(ctx); err == nil {
		t.Fatal("missing column accepted")
	}
	var failure struct{ Level string }
	if err := json.Unmarshal(output.Bytes(), &failure); err != nil || failure.Level != "ERROR" || strings.Contains(output.String(), "customer") {
		t.Fatal("failed statement diagnostics", failure.Level, err)
	}
	checkPoolErrors(t, db)
}

// checkPoolErrors distinguishes a canceled pool wait from using a closed connection.
func checkPoolErrors(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := pool.Stats()
	if before.InUse != 1 || before.MaxOpenConnections != 1 {
		t.Fatal(before)
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := (uptime.Monitor{}).Query(db).ByID(short, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("pool deadline", err)
	}
	after := pool.Stats()
	if after.WaitCount <= before.WaitCount {
		t.Fatal("pool wait was not counted", before, after)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	closed := db.Session(&gorm.Session{Initialized: true})
	closed.Statement.ConnPool = conn
	if _, err := (uptime.Monitor{}).Query(closed).ByID(ctx, 1); !errors.Is(err, sql.ErrConnDone) {
		t.Fatal("closed connection", err)
	}
}

// observedPool records the actual driver boundary independently of GORM's dry-run callbacks.
type observedPool struct {
	gorm.ConnPool
	reads int
	sql   string
	args  []any
}

// QueryContext captures the root even when later preloads use the same pool.
func (p *observedPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	p.reads++
	if p.reads == 1 {
		p.sql = query
		p.args = slices.Clone(args)
	}
	return p.ConnPool.QueryContext(ctx, query, args...)
}

// checkRootSQL compares SQL and bound argument order with a real filtered page and preload.
func checkRootSQL(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	const value = "private's name"
	if err := db.Exec("INSERT INTO monitors(id,name) VALUES(1,?)", value).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO checks(id,monitor_id,status) VALUES(1,1,'down')").Error; err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := dashboard.LogModelReads(db, slog.New(slog.NewTextHandler(&output, nil)), 0); err != nil {
		t.Fatal(err)
	}
	pool := &observedPool{ConnPool: db.Statement.ConnPool}
	db.Statement.ConnPool = pool
	m := uptime.Monitor{}
	q := m.Query(db).Where("name = ?", value).WhereHas(m.WithChecks().Where("status = ?", "down")).OrderByDesc("name").Limit(4).WithNotes()
	query, args, err := q.RootSQL(ctx)
	if err != nil || query == "" || strings.Contains(query, value) || strings.Contains(query, "notes") || len(args) < 2 || args[0] != value || pool.reads != 0 || output.Len() != 0 {
		t.Fatal(query, args, err, pool.reads, output.String())
	}
	rows, err := q.All(ctx)
	if err != nil || len(rows) != 1 || pool.reads != 2 || pool.sql != query || !reflect.DeepEqual(pool.args, args) {
		t.Fatal(rows, err, pool.reads, pool.sql, query, pool.args, args)
	}
	args[0] = "changed"
	again, bound, err := q.RootSQL(ctx)
	if err != nil || again != query || bound[0] != value {
		t.Fatal(again, bound, err)
	}
	plan, err := pool.QueryContext(ctx, "EXPLAIN "+query, bound...)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Next() {
		t.Fatal("empty plan", plan.Err())
	}
	if err := plan.Close(); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := q.RootSQL(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, bad := range []uptime.MonitorQuery{q.OrderBy("unknown"), q.WhereHas(nil), q.With(nil)} {
		if sql, args, err := bad.RootSQL(ctx); err == nil || sql != "" || args != nil {
			t.Fatal(sql, args, err)
		}
	}
	if err := db.Callback().Row().Before("gorm:row").Register("test:reject", func(tx *gorm.DB) { tx.AddError(gorm.ErrInvalidDB) }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.RootSQL(ctx); !errors.Is(err, gorm.ErrInvalidDB) {
		t.Fatal(err)
	}
}
