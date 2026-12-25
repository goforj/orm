package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/mattn/go-sqlite3"
)

// result records operation-level latency samples and whole-operation throughput.
type result struct {
	Workload        string    `json:"workload"`
	Client          string    `json:"client"`
	Strategy        string    `json:"strategy"`
	BatchSize       int       `json:"batch_size"`
	Workers         int       `json:"workers"`
	PoolSize        int       `json:"pool_size"`
	Samples         int       `json:"samples"`
	Operations      int       `json:"operations"`
	ReadOperations  int       `json:"read_operations"`
	WriteOperations int       `json:"write_operations"`
	NSPerOp         float64   `json:"ns_per_op"`
	Throughput      float64   `json:"throughput_ops_s"`
	P95NS           int64     `json:"p95_ns"`
	SampleNSPerOp   []float64 `json:"sample_ns_per_op"`
	Checksum        int64     `json:"checksum"`
	Verified        bool      `json:"verified"`
}

// report preserves environment and limitations alongside portable numeric results.
type report struct {
	SchemaVersion int            `json:"schema_version"`
	GeneratedAt   string         `json:"generated_at"`
	Environment   map[string]any `json:"environment"`
	Methodology   []string       `json:"methodology"`
	Unsupported   []string       `json:"unsupported"`
	Results       []result       `json:"results"`
}

// fixture loads the original 2000-post blog fixture into an isolated WAL database.
func fixture() (*sql.DB, func(), error) {
	script, err := os.ReadFile("../fixture.sql")
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "orm-alternatives-")
	if err != nil {
		return nil, nil, err
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "bench.sqlite")+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000")
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup := func() { db.Close(); os.RemoveAll(dir) }
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err = db.Exec(string(script)); err != nil {
		cleanup()
		return nil, nil, err
	}
	return db, cleanup, nil
}

// expectedPost independently describes the source fixture rather than trusting a client oracle.
func expectedPost(id int64) post {
	return post{ID: id, Title: fmt.Sprintf("Post %d", id), Published: id%2 == 1, Category: "news", BlogID: (id-1)/20 + 1}
}

// verifyRows checks every ordered scalar value and includes all fields in the checksum.
func verifyRows(workload string, id int64, rows []post, projected []projection) (int64, error) {
	if workload == "find" {
		if len(rows) != 1 || rows[0] != expectedPost(id) {
			return 0, fmt.Errorf("point read mismatch at %d", id)
		}
	} else {
		if id%2 == 0 {
			id++
		}
		if workload == "projection" {
			if len(projected) != 20 {
				return 0, fmt.Errorf("projection length %d", len(projected))
			}
			var sum int64
			for i, p := range projected {
				want := expectedPost(id + int64(i*2))
				if p.ID != want.ID || p.Title != want.Title {
					return 0, fmt.Errorf("projection mismatch at index %d", i)
				}
				sum += p.ID*17 + int64(len(p.Title))
			}
			return sum, nil
		}
		if len(rows) != 20 {
			return 0, fmt.Errorf("list length %d", len(rows))
		}
		for i, p := range rows {
			if p != expectedPost(id+int64(i*2)) {
				return 0, fmt.Errorf("list mismatch at index %d", i)
			}
		}
	}
	var sum int64
	for _, p := range rows {
		sum += p.ID*17 + p.BlogID*31 + int64(len(p.Title)*7+len(p.Category))
		if p.Published {
			sum++
		}
	}
	return sum, nil
}

// execute materializes the requested shape without correctness work inside timing.
func execute(ctx context.Context, c client, workload string, id int64) ([]post, []projection, error) {
	switch workload {
	case "find":
		p, err := c.find(ctx, id)
		return []post{p}, nil, err
	case "list":
		rows, err := c.list(ctx, id)
		return rows, nil, err
	case "projection":
		rows, err := c.project(ctx, id)
		return nil, rows, err
	default:
		return nil, nil, fmt.Errorf("unknown workload %q", workload)
	}
}

// preflight verifies boundary rows and both parities before any reported sample.
func preflight() error {
	db, cleanup, err := fixture()
	if err != nil {
		return err
	}
	defer cleanup()
	for _, api := range []string{"sql", "orm", "sqlx", "bob", "xorm"} {
		c, err := newClient(api, db)
		if err != nil {
			return err
		}
		for _, workload := range []string{"find", "list", "projection"} {
			ids := []int64{1, 2, 1960}
			if workload == "find" {
				ids = []int64{1, 2, 1999, 2000}
			}
			for _, id := range ids {
				rows, ps, err := execute(context.Background(), c, workload, id)
				if err == nil {
					_, err = verifyRows(workload, id, rows, ps)
				}
				if err != nil {
					return fmt.Errorf("%s/%s id=%d: %w", api, workload, id, err)
				}
			}
		}
	}
	return nil
}

// measure keeps fixture creation and full output verification outside each timed call.
func measure(workload, api string, samples, iterations int) (result, error) {
	strategies := map[string]string{"sql": "database/sql handwritten SQL", "orm": "GoForj ORM typed model query", "sqlx": "sqlx handwritten SQL and struct scan", "bob": "Bob SQLite query builder and StructMapper", "xorm": "XORM model query"}
	r := result{Workload: workload, Client: api, Strategy: strategies[api], Workers: 1, PoolSize: 1, Samples: samples, BatchSize: 1}
	var durations []int64
	var total time.Duration
	for range samples {
		db, cleanup, err := fixture()
		if err != nil {
			return r, err
		}
		c, err := newClient(api, db)
		if err != nil {
			cleanup()
			return r, err
		}
		var span time.Duration
		for i := range iterations {
			id := int64(i%1960 + 1)
			if workload == "find" {
				id = int64(i%2000 + 1)
			}
			before := time.Now()
			rows, ps, err := execute(context.Background(), c, workload, id)
			elapsed := time.Since(before)
			if err != nil {
				cleanup()
				return r, err
			}
			sum, err := verifyRows(workload, id, rows, ps)
			if err != nil {
				cleanup()
				return r, err
			}
			span += elapsed
			durations = append(durations, elapsed.Nanoseconds())
			r.Checksum += sum
			r.Operations++
			r.ReadOperations++
		}
		cleanup()
		total += span
		r.SampleNSPerOp = append(r.SampleNSPerOp, float64(span.Nanoseconds())/float64(iterations))
	}
	slices.Sort(durations)
	r.P95NS = durations[int(math.Ceil(.95*float64(len(durations))))-1]
	r.NSPerOp = float64(total.Nanoseconds()) / float64(r.Operations)
	r.Throughput = float64(r.Operations) / total.Seconds()
	r.Verified = true
	return r, nil
}

// run emits a separate report because these APIs are compared only on read workloads.
func run(samples, iterations int) (report, error) {
	if samples < 1 || iterations < 1 {
		return report{}, fmt.Errorf("samples and iterations must be positive")
	}
	sqliteVersion, _, _ := sqlite3.Version()
	info := map[string]any{
		"sqlite_version":        sqliteVersion,
		"samples":               samples,
		"iterations_per_worker": iterations,
		"go":                    runtime.Version(),
		"goos":                  runtime.GOOS,
		"goarch":                runtime.GOARCH,
		"cpus":                  runtime.NumCPU(),
		"gomaxprocs":            runtime.GOMAXPROCS(0),
		"journal_mode":          "wal",
		"synchronous":           "normal",
	}
	modules := map[string]string{
		"goforj.dev/orm":              "orm",
		"github.com/mattn/go-sqlite3": "sqlite_driver",
		"github.com/jmoiron/sqlx":     "sqlx",
		"github.com/stephenafamo/bob": "bob",
		"xorm.io/xorm":                "xorm",
	}
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range build.Deps {
			if key, expected := modules[dep.Path]; expected && dep.Replace == nil && dep.Version != "" {
				info[key] = dep.Version
				delete(modules, dep.Path)
			}
		}
	}
	if len(modules) > 0 {
		return report{}, fmt.Errorf("missing published client versions or local replacements: %v", modules)
	}
	r := report{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Environment:   info,
		Methodology: []string{
			"Secondary SQLite read-only comparison, separate from the main ORM chart. Original ../fixture.sql: 100 blogs, 2000 posts, 4000 comments.",
			"Each client uses one database/sql connection on an independent temporary file-backed SQLite WAL database with synchronous NORMAL and busy timeout 5000ms. Fixture loading and wrapper construction are excluded.",
			"Point reads retrieve all five post columns by primary key; lists retrieve twenty published posts ordered by id with a variable lower bound; projections use the same list but select only id and title.",
			"Timed calls include query construction, execution, scanning, and result allocation. SQL and sqlx use handwritten SQL; Bob uses its SQLite builder and StructMapper rather than generated models; XORM uses model sessions; GoForj ORM uses its public typed mapping API. No explicit transaction, application-level prepared statement, or result cache is used.",
			"Boundary-value preflight checks every client before measurement. Every measured result is verified against the fixture formula outside timing, including all scalar columns and ordered membership. No per-sample warmup; first-use query and mapping initialization is included.",
			"Client order rotates between workloads. Per-sample ns/op, aggregate throughput, nearest-rank p95 operation latency, and verified checksums are reported without trimming. Short runs are smoke checks, not performance evidence.",
		}, Unsupported: []string{"No relationships, writes, concurrency, remote engines, allocations, or RSS are compared.", "Bob generated model APIs are outside this scoped query-builder comparison."}}
	if err := preflight(); err != nil {
		return r, err
	}
	apis := []string{"sql", "orm", "sqlx", "bob", "xorm"}
	for index, workload := range []string{"find", "list", "projection"} {
		for j := range len(apis) {
			api := apis[(index+j)%len(apis)]
			res, err := measure(workload, api, samples, iterations)
			if err != nil {
				return r, fmt.Errorf("%s/%s: %w", workload, api, err)
			}
			r.Results = append(r.Results, res)
		}
	}
	return r, nil
}

// main writes a complete report only after all client outputs pass verification.
func main() {
	samples := flag.Int("samples", 10, "independent samples per result")
	iterations := flag.Int("iterations", 1000, "operations per sample")
	out := flag.String("out", "report.json", "JSON report path, or - for stdout")
	flag.Parse()
	r, err := run(*samples, *iterations)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		panic(err)
	}
	data = append(data, '\n')
	if *out == "-" {
		_, err = os.Stdout.Write(data)
	} else {
		tmp, e := os.CreateTemp(filepath.Dir(*out), ".alternatives-*.json")
		if e != nil {
			err = e
		} else {
			defer os.Remove(tmp.Name())
			_, err = tmp.Write(data)
			closeErr := tmp.Close()
			if err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Rename(tmp.Name(), *out)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
