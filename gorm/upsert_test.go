package orm_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// item carries external identity, importer-owned data, and an operator-owned label.
type item struct {
	ID, Revision        int64
	Source, Name, Label string
}

// itemQuery represents the generated query wrapper for the test catalog.
type itemQuery struct {
	orm.Query[item, int64, itemQuery]
}

// items binds a catalog fixture with the same scalar mapping as a generated query.
func items(db *gorm.DB, name string) itemQuery {
	t := orm.Model(db, name, "id", func(r *item) *int64 { return &r.ID })
	orm.Field(t, "source", func(r *item) *string { return &r.Source })
	orm.Field(t, "name", func(r *item) *string { return &r.Name })
	orm.Field(t, "revision", func(r *item) *int64 { return &r.Revision })
	orm.Field(t, "label", func(r *item) *string { return &r.Label })
	return orm.Start(t, func(q orm.Query[item, int64, itemQuery]) itemQuery { return itemQuery{q} })
}

// TestImports tests contention between separate writers and rollback after a later import fails.
func TestImports(t *testing.T) {
	drivers := []gorm.Dialector{sqlite.Open(filepath.Join(t.TempDir(), "catalog.db") + "?_pragma=busy_timeout(10000)")}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		drivers = append(drivers, postgres.Open(dsn))
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		drivers = append(drivers, mysql.Open(dsn))
	}
	for _, d := range drivers {
		t.Run(d.Name(), func(t *testing.T) { checkImports(t, d) })
	}
}

// checkImports checks database uniqueness and caller-visible fields through the public methods.
func checkImports(t *testing.T, d gorm.Dialector) {
	ctx := t.Context()
	db, table := openImportTable(t, d)
	q := items(db, table)
	conflict := orm.Conflict{Columns: []string{"source", "name"}, Update: []string{"revision"}}
	defaults := item{Source: "dc", Name: "router", Label: "operator", Revision: 1}
	type outcome struct {
		r   item
		err error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			r, err := q.FindOrCreate(ctx, defaults, conflict.Columns...)
			results <- outcome{r, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.r != b.r || a.r.ID == 0 {
		t.Fatal(a, b)
	}
	rows := []item{{Source: "dc", Name: "router", Label: "ignored", Revision: 2}, {Source: "dc", Name: "switch", Label: "other", Revision: 3}}
	for range 2 {
		if err := q.UpsertMany(ctx, rows, conflict); err != nil {
			t.Fatal(err)
		}
	}
	indexed := make(chan error, 2)
	for range 2 {
		go func() { indexed <- q.UpsertMany(ctx, rows, conflict) }()
	}
	e1, e2 := <-indexed, <-indexed
	if e1 != nil || e2 != nil {
		t.Fatal("concurrent indexers", e1, e2)
	}
	got, err := q.ByID(ctx, a.r.ID)
	if err != nil || got.Label != "operator" || got.Revision != 2 || rows[0].ID != 0 {
		t.Fatal(got, err)
	}
	first := rows[0]
	first.Revision = 9
	if err := q.Upsert(ctx, first, orm.Conflict{Columns: conflict.Columns}); err != nil {
		t.Fatal(err)
	}
	got, err = q.ByID(ctx, a.r.ID)
	if err != nil || got.Revision != 2 {
		t.Fatal(got, err)
	}
	bad := []item{{Source: "dc", Name: "rollback", Label: "temporary"}, {Source: "else", Name: "unrelated", Label: "operator"}}
	if err := q.UpsertMany(ctx, bad, conflict); err == nil {
		t.Fatal("accepted unrelated unique violation")
	}
	n, err := q.Count(ctx)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := items(tx, table).UpsertMany(ctx, bad, conflict); err == nil {
			return errors.New("failed to reject conflicting batch")
		}
		return items(tx, table).Upsert(ctx, item{Source: "dc", Name: "after", Label: "after"}, conflict)
	})
	if err != nil {
		t.Fatal(err)
	}
	assigned := item{ID: 900, Source: "manual", Name: "manual", Label: "manual"}
	byID := orm.Conflict{Columns: []string{"id"}, Update: []string{"revision"}}
	if err := q.Upsert(ctx, assigned, byID); err != nil {
		t.Fatal(err)
	}
	assigned.Revision = 3
	if err := q.Upsert(ctx, assigned, byID); err != nil {
		t.Fatal(err)
	}
	persisted, err := q.ByID(ctx, assigned.ID)
	if err != nil || persisted != assigned {
		t.Fatal(persisted, err)
	}
	if err := q.Upsert(ctx, assigned, conflict); err == nil {
		t.Fatal("assigned ID with a natural conflict key")
	}
	if err := q.UpsertMany(ctx, nil, conflict); err != nil {
		t.Fatal(err)
	}
	if err := q.Where("id = ?", 900).Upsert(ctx, assigned, byID); err == nil {
		t.Fatal("discarded filter")
	}
	nullable := orm.Model(db, table, "id", func(r *counter) *int64 { return &r.ID })
	orm.Field(nullable, "label", func(r *counter) **string { return &r.Note })
	labelQuery := orm.Start(nullable, func(q orm.Query[counter, int64, counterQuery]) counterQuery { return counterQuery{q} })
	if err := labelQuery.Upsert(ctx, counter{}, orm.Conflict{Columns: []string{"label"}}); err == nil {
		t.Fatal("accepted NULL conflict key")
	}
	for _, invalid := range []orm.Conflict{{}, {Columns: []string{"revision"}}, {Columns: []string{"id"}}, {Columns: []string{"name", "name"}}, {Columns: conflict.Columns, Update: []string{"name"}}} {
		if err := q.Upsert(ctx, defaults, invalid); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
	checkImportChunks(t, db, table, conflict)
	if d.Name() == "mysql" {
		checkEarlierCollision(t, db, table)
		checkImportRetries(t, db, table)
	}
}

// openImportTable gives each import scenario a target index and an independent unique constraint.
func openImportTable(t testing.TB, d gorm.Dialector) (*gorm.DB, string) {
	t.Helper()
	return importTable(t, d, "source VARCHAR(64) NOT NULL,name VARCHAR(64) NOT NULL,revision BIGINT NOT NULL,label VARCHAR(64) NOT NULL UNIQUE, UNIQUE(source,name)")
}

// importTable gives concurrent import tests private tables with real unique indexes.
func importTable(t testing.TB, d gorm.Dialector, columns string) (*gorm.DB, string) {
	t.Helper()
	db, err := gorm.Open(d, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	table := fmt.Sprintf("orm_import_%d", time.Now().UnixNano())
	key := map[string]string{"sqlite": "INTEGER PRIMARY KEY", "postgres": "BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY", "mysql": "BIGINT AUTO_INCREMENT PRIMARY KEY"}[d.Name()]
	if err := db.Exec("CREATE TABLE " + table + " (id " + key + ", " + columns + ")").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP TABLE " + table).Error; err != nil {
			t.Error(err)
		}
	})
	return db, table
}

// BenchmarkImport measures updates with distinct values and a competing unique index.
func BenchmarkImport(b *testing.B) {
	d := gorm.Dialector(sqlite.Open(":memory:"))
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		d = postgres.Open(dsn)
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		d = mysql.Open(dsn)
	}
	b.Run(d.Name(), func(b *testing.B) {
		db, table := openImportTable(b, d)
		q := items(db, table)
		conflict := orm.Conflict{Columns: []string{"source", "name"}, Update: []string{"revision"}}
		rows := make([]item, 32)
		for i := range rows {
			name := fmt.Sprint("item-", i)
			rows[i] = item{Source: "catalog", Name: name, Label: name}
		}
		if err := q.UpsertMany(b.Context(), rows, conflict); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			for i := range rows {
				rows[i].Revision++
			}
			if err := q.UpsertMany(b.Context(), rows, conflict); err != nil {
				b.Fatal(err)
			}
		}
		if n, err := q.Where("revision = ?", rows[0].Revision).Count(b.Context()); err != nil || n != int64(len(rows)) {
			b.Fatal(n, err)
		}
	})
}

// importTrace counts data statements separately from savepoints and index discovery.
type importTrace struct {
	logger.Interface
	inserts, updates, reads int
}

// Trace records only statements touching the catalog data.
func (log *importTrace) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	query, _ := sql()
	switch {
	case strings.HasPrefix(query, "INSERT "):
		log.inserts++
	case strings.HasPrefix(query, "UPDATE "):
		log.updates++
	case strings.HasPrefix(query, "SELECT ") && !strings.Contains(query, "information_schema"):
		log.reads++
	}
}

// checkImportChunks covers repeated targets, per-row data and savepoints across the chunk boundary.
func checkImportChunks(t *testing.T, db *gorm.DB, table string, conflict orm.Conflict) {
	t.Helper()
	ctx := t.Context()
	log := &importTrace{Interface: logger.Discard}
	q := items(db.Session(&gorm.Session{Logger: log}), table)
	rows := make([]item, 130)
	for i := range rows {
		name := fmt.Sprintf("bulk-%03d", i)
		rows[i] = item{Source: "bulk", Name: name, Label: name, Revision: int64(i + 1)}
	}
	if err := q.UpsertMany(ctx, rows, conflict); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].Revision = -int64(i)
		rows[i].Label = "ignored"
	}
	original := slices.Clone(rows)
	log.inserts, log.updates, log.reads = 0, 0, 0
	if err := q.UpsertMany(ctx, rows, conflict); err != nil {
		t.Fatal(err)
	}
	wantInserts, wantUpdates := 2, 0
	if db.Dialector.Name() == "mysql" {
		wantInserts, wantUpdates = len(rows), len(rows)
	}
	if log.inserts != wantInserts || log.updates != wantUpdates || log.reads != 0 || !slices.Equal(original, rows) {
		t.Fatal("import shape", log.inserts, log.updates, log.reads)
	}
	persisted, err := q.Where("source = ?", "bulk").OrderBy("name").All(ctx)
	if err != nil || len(persisted) != len(rows) {
		t.Fatal(len(persisted), err)
	}
	for i, row := range persisted {
		if row.Revision != rows[i].Revision || row.Name != rows[i].Name || row.Label != row.Name {
			t.Fatal(i, row)
		}
	}
	repeated := []item{rows[0], rows[1], rows[0]}
	repeated[0].Revision = 401
	repeated[2].Revision = 402
	if err := q.UpsertMany(ctx, repeated, conflict); err != nil {
		t.Fatal(err)
	}
	if got, err := q.ByID(ctx, persisted[0].ID); err != nil || got.Revision != 402 {
		t.Fatal("input order", got, err)
	}
	repeated[2].Revision = 403
	if err := q.UpsertMany(ctx, repeated, orm.Conflict{Columns: conflict.Columns}); err != nil {
		t.Fatal(err)
	}
	if got, err := q.ByID(ctx, persisted[0].ID); err != nil || got.Revision != 402 {
		t.Fatal("do nothing", got, err)
	}
	fresh := item{Source: "dupe", Name: "fresh", Label: "first", Revision: 1}
	later := fresh
	later.Label = "second"
	later.Revision = 2
	if err := q.UpsertMany(ctx, []item{fresh, later}, conflict); err != nil {
		t.Fatal(err)
	}
	if got, err := q.Where("source = ?", "dupe").First(ctx); err != nil || got.Label != fresh.Label || got.Revision != later.Revision {
		t.Fatal("first insert, last update", got, err)
	}
	invalid := append(slices.Clone(repeated), item{Source: "bad", Name: "bad", Label: "operator"})
	if err := q.UpsertMany(ctx, invalid, conflict); err == nil {
		t.Fatal("ignored unique failure after repeated match")
	}
	if got, err := q.ByID(ctx, persisted[0].ID); err != nil || got.Revision != 402 {
		t.Fatal("partial repeated import", got, err)
	}
	bad := slices.Clone(rows)
	bad[len(bad)-1] = item{Source: "new", Name: "new", Label: "operator"}
	err = db.Session(&gorm.Session{DisableNestedTransaction: true}).Transaction(func(tx *gorm.DB) error {
		root := items(tx, table)
		if err := root.UpsertMany(ctx, bad, conflict); err == nil {
			return errors.New("accepted competing unique constraint")
		}
		return root.Upsert(ctx, item{Source: "outer", Name: "keep", Label: "keep"}, conflict)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := q.ByID(ctx, persisted[0].ID); err != nil || got.Revision != 402 {
		t.Fatal("partial chunk", got, err)
	}
	if exists, err := q.Where("source = ?", "outer").Exists(ctx); err != nil || !exists {
		t.Fatal("outer commit", err)
	}
	bad[len(bad)-1].ID = 44
	if err := q.UpsertMany(ctx, bad, conflict); err == nil || !strings.Contains(err.Error(), "row 129") {
		t.Fatal("validation index", err)
	}
	if got, err := q.ByID(ctx, persisted[0].ID); err != nil || got.Revision != 402 {
		t.Fatal("partial invalid import", got, err)
	}
}

// binaryItem checks that a byte key reaches the driver as a single scalar.
type binaryItem struct {
	ID       int64
	Code     []byte
	Revision int64
}

// binaryQuery uses the same key mapping as a generated binary column.
type binaryQuery struct {
	orm.Query[binaryItem, int64, binaryQuery]
}

// TestBinaryConflict checks both winner lookup and duplicate reconciliation on a binary index.
func TestBinaryConflict(t *testing.T) {
	for _, d := range writeDialects(filepath.Join(t.TempDir(), "binary.db")) {
		t.Run(d.Name(), func(t *testing.T) {
			column := map[string]string{"sqlite": "BLOB", "postgres": "BYTEA", "mysql": "VARBINARY(32)"}[d.Name()]
			db, name := importTable(t, d, "code "+column+" NOT NULL UNIQUE, revision BIGINT NOT NULL")
			table := orm.Model(db, name, "id", func(r *binaryItem) *int64 { return &r.ID })
			orm.Field(table, "code", func(r *binaryItem) *[]byte { return &r.Code })
			orm.Field(table, "revision", func(r *binaryItem) *int64 { return &r.Revision })
			q := orm.Start(table, func(q orm.Query[binaryItem, int64, binaryQuery]) binaryQuery { return binaryQuery{q} })
			ctx := t.Context()
			if err := db.Callback().Create().After("gorm:create").Register("test:consume", func(tx *gorm.DB) {
				values := *tx.Statement.Dest.(*map[string]any)
				clear(values["code"].([]byte))
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := q.FindOrCreate(ctx, binaryItem{}, "code"); err == nil {
				t.Fatal("accepted NULL key")
			}
			for _, code := range [][]byte{{0, 1, 255}, {1, 0, 255}, {}} {
				in := binaryItem{Code: slices.Clone(code), Revision: 1}
				row, err := q.FindOrCreate(ctx, in, "code")
				if err != nil || row.ID == 0 || !slices.Equal(row.Code, code) || !slices.Equal(in.Code, code) {
					t.Fatal(code, row, err)
				}
				in.Revision = 2
				if err := q.Upsert(ctx, in, orm.Conflict{Columns: []string{"code"}, Update: []string{"revision"}}); err != nil {
					t.Fatal(err)
				}
				winner, err := q.FindOrCreate(ctx, in, "code")
				if err != nil || winner.ID != row.ID || winner.Revision != 2 {
					t.Fatal(winner, err)
				}
			}
			if n, err := q.Count(ctx); err != nil || n != 3 {
				t.Fatal(n, err)
			}
		})
	}
}
