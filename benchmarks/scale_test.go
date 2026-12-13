package benchmarks

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// sample includes both variable-length and nullable destinations.
type sample struct {
	ID      int64
	Note    *string
	Payload []byte
}

// wideSample stresses projection setup and copying large result slices.
type wideSample struct {
	ID                                               int64
	Note                                             *string
	Payload                                          []byte
	A01, A02, A03, A04, A05, A06, A07, A08, A09, A10 int64
	A11, A12, A13, A14, A15, A16, A17, A18, A19, A20 int64
	A21, A22, A23, A24, A25, A26, A27, A28, A29, A30 int64
}

// openSamples caches the mapping as generated models do.
var openSamples = orm.PrepareModel(func(db *gorm.DB) orm.Table[sample, int64] {
	t := orm.Model(db, "samples", "id", func(r *sample) *int64 { return &r.ID })
	orm.Field(t, "note", func(r *sample) **string { return &r.Note })
	orm.Field(t, "payload", func(r *sample) *[]byte { return &r.Payload })
	return t
})

// openWideSamples maps each integer directly without reflection in the measured loop.
var openWideSamples = orm.PrepareModel(func(db *gorm.DB) orm.Table[wideSample, int64] {
	t := orm.Model(db, "samples", "id", func(r *wideSample) *int64 { return &r.ID })
	orm.Field(t, "note", func(r *wideSample) **string { return &r.Note })
	orm.Field(t, "payload", func(r *wideSample) *[]byte { return &r.Payload })
	orm.Field(t, "a01", func(r *wideSample) *int64 { return &r.A01 })
	orm.Field(t, "a02", func(r *wideSample) *int64 { return &r.A02 })
	orm.Field(t, "a03", func(r *wideSample) *int64 { return &r.A03 })
	orm.Field(t, "a04", func(r *wideSample) *int64 { return &r.A04 })
	orm.Field(t, "a05", func(r *wideSample) *int64 { return &r.A05 })
	orm.Field(t, "a06", func(r *wideSample) *int64 { return &r.A06 })
	orm.Field(t, "a07", func(r *wideSample) *int64 { return &r.A07 })
	orm.Field(t, "a08", func(r *wideSample) *int64 { return &r.A08 })
	orm.Field(t, "a09", func(r *wideSample) *int64 { return &r.A09 })
	orm.Field(t, "a10", func(r *wideSample) *int64 { return &r.A10 })
	orm.Field(t, "a11", func(r *wideSample) *int64 { return &r.A11 })
	orm.Field(t, "a12", func(r *wideSample) *int64 { return &r.A12 })
	orm.Field(t, "a13", func(r *wideSample) *int64 { return &r.A13 })
	orm.Field(t, "a14", func(r *wideSample) *int64 { return &r.A14 })
	orm.Field(t, "a15", func(r *wideSample) *int64 { return &r.A15 })
	orm.Field(t, "a16", func(r *wideSample) *int64 { return &r.A16 })
	orm.Field(t, "a17", func(r *wideSample) *int64 { return &r.A17 })
	orm.Field(t, "a18", func(r *wideSample) *int64 { return &r.A18 })
	orm.Field(t, "a19", func(r *wideSample) *int64 { return &r.A19 })
	orm.Field(t, "a20", func(r *wideSample) *int64 { return &r.A20 })
	orm.Field(t, "a21", func(r *wideSample) *int64 { return &r.A21 })
	orm.Field(t, "a22", func(r *wideSample) *int64 { return &r.A22 })
	orm.Field(t, "a23", func(r *wideSample) *int64 { return &r.A23 })
	orm.Field(t, "a24", func(r *wideSample) *int64 { return &r.A24 })
	orm.Field(t, "a25", func(r *wideSample) *int64 { return &r.A25 })
	orm.Field(t, "a26", func(r *wideSample) *int64 { return &r.A26 })
	orm.Field(t, "a27", func(r *wideSample) *int64 { return &r.A27 })
	orm.Field(t, "a28", func(r *wideSample) *int64 { return &r.A28 })
	orm.Field(t, "a29", func(r *wideSample) *int64 { return &r.A29 })
	orm.Field(t, "a30", func(r *wideSample) *int64 { return &r.A30 })
	return t
})

// scanFixture varies the integer columns independently so scan-order mistakes cannot pass.
func scanFixture(t testing.TB, d gorm.Dialector, n int) (*gorm.DB, *readCounter) {
	t.Helper()
	db, err := gorm.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	binary := "BLOB"
	blob := "X'00ff41'"
	if d.Name() == "postgres" {
		binary = "BYTEA"
		blob = "decode('00ff41','hex')"
	}
	cols := "id BIGINT PRIMARY KEY, note VARCHAR(8), payload " + binary
	var values strings.Builder
	for j := 1; j <= 30; j++ {
		cols += fmt.Sprintf(",a%02d BIGINT", j)
		fmt.Fprintf(&values, ",%d", j)
	}
	if err := db.Exec("CREATE TEMPORARY TABLE samples (" + cols + ")").Error; err != nil {
		t.Fatal(err)
	}
	var batch []string
	for i := 1; i <= n; i++ {
		note, payload := "'ready'", blob
		if i%2 == 0 {
			note = "NULL"
		}
		if i%3 == 0 {
			payload = "NULL"
		}
		batch = append(batch, fmt.Sprintf("(%d,%s,%s%s)", i, note, payload, values.String()))
		if len(batch) == 500 || i == n {
			if err := db.Exec("INSERT INTO samples VALUES " + strings.Join(batch, ",")).Error; err != nil {
				t.Fatal(err)
			}
			batch = batch[:0]
		}
	}
	counter := &readCounter{DB: pool}
	db.Statement.ConnPool = counter
	return db, counter
}

// scanCase gives each client an identical projection and expected result.
type scanCase[M any] struct {
	open    func(*gorm.DB) orm.Table[M, int64]
	columns string
	scan    func(*sql.Rows, *M) error
	want    func(sample) M
}

// narrow reads just the variable fields and primary key.
var narrow = scanCase[sample]{
	open:    openSamples,
	columns: "id,note,payload",
	scan:    func(rows *sql.Rows, r *sample) error { return rows.Scan(&r.ID, &r.Note, &r.Payload) },
	want:    func(r sample) sample { return r },
}

// wide reads the full row in declaration order.
var wide = scanCase[wideSample]{
	open:    openWideSamples,
	columns: "*",
	scan: func(rows *sql.Rows, r *wideSample) error {
		return rows.Scan(&r.ID, &r.Note, &r.Payload,
			&r.A01, &r.A02, &r.A03, &r.A04, &r.A05, &r.A06, &r.A07, &r.A08, &r.A09, &r.A10,
			&r.A11, &r.A12, &r.A13, &r.A14, &r.A15, &r.A16, &r.A17, &r.A18, &r.A19, &r.A20,
			&r.A21, &r.A22, &r.A23, &r.A24, &r.A25, &r.A26, &r.A27, &r.A28, &r.A29, &r.A30)
	},
	want: func(r sample) wideSample {
		return wideSample{r.ID, r.Note, r.Payload,
			1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
			11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
			21, 22, 23, 24, 25, 26, 27, 28, 29, 30}
	},
}

// reader keeps query construction and materialization inside the timed operation.
func (s scanCase[M]) reader(ctx context.Context, db *gorm.DB, c *readCounter, api string, n int) func() ([]M, error) {
	switch api {
	case "goforj":
		return func() ([]M, error) { return s.open(db).Limit(n).All(ctx) }
	case "gorm":
		return func() ([]M, error) {
			var result []M
			err := db.WithContext(ctx).Table("samples").Select(s.columns).Order("id").Limit(n).Find(&result).Error
			return result, err
		}
	case "sql":
		query := fmt.Sprintf("SELECT %s FROM samples ORDER BY id LIMIT %d", s.columns, n)
		return func() ([]M, error) {
			rows, err := c.QueryContext(ctx, query)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			result := make([]M, 0, n)
			for rows.Next() {
				var zero M
				result = append(result, zero)
				if err := s.scan(rows, &result[len(result)-1]); err != nil {
					return nil, err
				}
			}
			return result, rows.Err()
		}
	default:
		panic(api)
	}
}

// checkedReader validates every field after the driver has released its buffers.
func (s scanCase[M]) checkedReader(t testing.TB, db *gorm.DB, c *readCounter, api string, n int) func() ([]M, error) {
	t.Helper()
	read := s.reader(t.Context(), db, c, api, n)
	c.reads = 0
	rows, err := read()
	if err != nil || len(rows) != n || c.reads != 1 {
		t.Fatalf("%s: rows=%d reads=%d err=%v", api, len(rows), c.reads, err)
	}
	for i := range rows {
		note := "ready"
		r := sample{int64(i + 1), &note, []byte{0, 255, 65}}
		if r.ID%2 == 0 {
			r.Note = nil
		}
		if r.ID%3 == 0 {
			r.Payload = nil
		}
		if !reflect.DeepEqual(rows[i], s.want(r)) {
			t.Fatalf("%s row %d: got %+v, want %+v", api, i, rows[i], s.want(r))
		}
	}
	c.reads = 0
	return read
}

// measureScan isolates per-query costs from fixture setup and the first schema lookup.
func (s scanCase[M]) measureScan(b *testing.B, db *gorm.DB, c *readCounter, api string, n int) {
	read := s.checkedReader(b, db, c, api, n)
	b.ReportAllocs()
	for b.Loop() {
		rows, err := read()
		if err != nil || len(rows) != n {
			b.Fatal(len(rows), err)
		}
	}
	if c.reads != b.N {
		b.Fatalf("%d reads in %d iterations", c.reads, b.N)
	}
	b.ReportMetric(float64(c.reads)/float64(b.N), "reads/op")
	b.ReportMetric(float64(n), "rows/op")
}

// BenchmarkScan measures how allocation and latency scale with page width and length.
func BenchmarkScan(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, n := range []int{10, 100, 1000, 10000} {
			for _, shape := range []string{"narrow", "wide"} {
				measure := narrow.measureScan
				if shape == "wide" {
					measure = wide.measureScan
				}
				for _, api := range []string{"sql", "gorm", "goforj"} {
					b.Run(fmt.Sprintf("db=%s/rows=%d/shape=%s/api=%s", d.Name(), n, shape, api), func(b *testing.B) {
						db, c := scanFixture(b, d, n)
						measure(b, db, c, api, n)
					})
				}
			}
		}
	}
}

// TestScanPages verifies all three readers on a page ending in a partial seed batch.
func TestScanPages(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, c := scanFixture(t, d, 503)
			for _, api := range []string{"sql", "gorm", "goforj"} {
				narrow.checkedReader(t, db, c, api, 503)
				wide.checkedReader(t, db, c, api, 503)
			}
			if err := db.Exec("UPDATE samples SET payload = ? WHERE id = 1", []byte{}).Error; err != nil {
				t.Fatal(err)
			}
			empty, err := openSamples(db).ByID(t.Context(), 1)
			if err != nil || empty.Payload == nil || len(empty.Payload) != 0 {
				t.Fatalf("empty binary: %#v, %v", empty.Payload, err)
			}
		})
	}
}

// TestLargeReads checks variable-length fields and scan order across multiple blocks.
func TestLargeReads(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			const n = 4097
			db, c := scanFixture(t, d, n)
			narrow.checkGrowth(t, db, c, n)
			wide.checkGrowth(t, db, c, n)
		})
	}
}

// checkGrowth compares unbounded and sparse reads with an independently scanned page.
func (s scanCase[M]) checkGrowth(t *testing.T, db *gorm.DB, c *readCounter, n int) {
	t.Helper()
	want, err := s.reader(t.Context(), db, c, "sql", n)()
	if err != nil {
		t.Fatal(err)
	}
	q := s.open(db)
	for _, read := range []func(context.Context) ([]M, error){q.All, q.Limit(1_000_000).All} {
		c.reads = 0
		rows, err := read(t.Context())
		if err != nil || c.reads != 1 || !reflect.DeepEqual(rows, want) {
			t.Fatalf("rows=%d reads=%d err=%v", len(rows), c.reads, err)
		}
	}
}

// BenchmarkLargeReads compares growth with no limit, a full page and a sparse page.
func BenchmarkLargeReads(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, n := range []int{1025, 10000, 20000} {
			b.Run(fmt.Sprintf("%s/%d", d.Name(), n), func(b *testing.B) {
				db, c := scanFixture(b, d, n)
				b.Run("narrow", func(b *testing.B) { narrow.measureGrowth(b, db, c, n) })
				b.Run("wide", func(b *testing.B) { wide.measureGrowth(b, db, c, n) })
			})
		}
	}
}

// measureGrowth reports the result slice capacity in bytes, excluding referenced values.
func (s scanCase[M]) measureGrowth(b *testing.B, db *gorm.DB, c *readCounter, n int) {
	q := s.open(db)
	for _, tc := range []struct {
		name string
		read func(context.Context) ([]M, error)
	}{{"all", q.All}, {"full", q.Limit(n).All}, {"sparse", q.Limit(1_000_000).All}} {
		b.Run(tc.name, func(b *testing.B) {
			c.reads = 0
			var capacity int
			b.ReportAllocs()
			for b.Loop() {
				rows, err := tc.read(b.Context())
				if err != nil || len(rows) != n {
					b.Fatal(len(rows), err)
				}
				capacity = cap(rows)
			}
			if c.reads != b.N {
				b.Fatal(c.reads, b.N)
			}
			b.ReportMetric(float64(capacity)*float64(reflect.TypeFor[M]().Size()), "inline-B")
		})
	}
}
