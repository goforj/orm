package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

// schema is authoritative for sqlc generation and fixture creation.
//
//go:embed schema.sql
var schema string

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

// fixture opens a file-backed WAL database with identical settings for every client.
func fixture(workers int) (*sql.DB, func(), error) {
	dir, e := os.MkdirTemp("", "orm-extended-")
	if e != nil {
		return nil, nil, e
	}
	cleanup := func() { os.RemoveAll(dir) }
	db, e := sql.Open("sqlite3", filepath.Join(dir, "bench.sqlite")+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000")
	if e != nil {
		cleanup()
		return nil, nil, e
	}
	closeAll := func() { db.Close(); cleanup() }
	db.SetMaxOpenConns(workers)
	db.SetMaxIdleConns(workers)
	if _, e = db.Exec(schema); e != nil {
		closeAll()
		return nil, nil, e
	}
	tx, e := db.Begin()
	if e != nil {
		closeAll()
		return nil, nil, e
	}
	stmt, e := tx.Prepare("INSERT INTO nodes(name,parent_id,status) VALUES(?,?,?)")
	if e != nil {
		tx.Rollback()
		closeAll()
		return nil, nil, e
	}
	add := func(name string, parent int64) int64 {
		r, err := stmt.Exec(name, parent, "ready")
		if err != nil {
			panic(err)
		}
		id, err := r.LastInsertId()
		if err != nil {
			panic(err)
		}
		return id
	}
	for i := 1; i <= 1000; i++ {
		add(fmt.Sprintf("seed-%d", i), -1)
	}
	add("empty", -1)
	skew := add("skew", -1)
	large := add("large", -1)
	for i := range 128 {
		p := add(fmt.Sprintf("skew-%d", i), skew)
		leaves := 0
		if i == 0 {
			leaves = 256
		}
		for j := range leaves {
			add(fmt.Sprintf("skew-%d-%d", i, j), p)
		}
	}
	for i := range 1000 {
		p := add(fmt.Sprintf("large-%d", i), large)
		add(fmt.Sprintf("large-%d-leaf", i), p)
	}
	stmt.Close()
	for i := 1; i <= 128; i++ {
		if _, e = tx.Exec("INSERT INTO links(source_id,target_id) VALUES(?,?)", skew, i); e != nil {
			tx.Rollback()
			closeAll()
			return nil, nil, e
		}
	}
	for i := 64; i <= 255; i++ {
		if _, e = tx.Exec("INSERT INTO links(source_id,target_id) VALUES(?,?)", large, i); e != nil {
			tx.Rollback()
			closeAll()
			return nil, nil, e
		}
	}
	if e = tx.Commit(); e != nil {
		closeAll()
		return nil, nil, e
	}
	// Hold all connections at once so opening and PRAGMA initialization finish before timing.
	conns := make([]*sql.Conn, 0, workers)
	for range workers {
		conn, err := db.Conn(context.Background())
		if err != nil {
			for _, c := range conns {
				c.Close()
			}
			closeAll()
			return nil, nil, err
		}
		conns = append(conns, conn)
		var timeout int
		if err = conn.QueryRowContext(context.Background(), "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
			for _, c := range conns {
				c.Close()
			}
			closeAll()
			return nil, nil, fmt.Errorf("busy_timeout=%d: %v", timeout, err)
		}
	}
	for _, conn := range conns {
		conn.Close()
	}
	return db, closeAll, nil
}

// graphChecksum exposes a compact checksum; equalGraph independently checks every membership.
func graphChecksum(n node) int64 {
	sum := n.ID*17 + n.ParentID*31 + int64(len(n.Name)*7+len(n.Status))
	for _, child := range n.Children {
		sum += graphChecksum(child)
	}
	for _, target := range n.Targets {
		sum += graphChecksum(target)
	}
	return sum
}

// verifyBatch checks every persisted input and every requested generated key outside timing.
func verifyBatch(db *sql.DB, op string, size, sequence int, rows []node) error {
	if op == "update" {
		var count int
		if e := db.QueryRow("SELECT count(*) FROM nodes WHERE id BETWEEN 1 AND ? AND status=?", size, fmt.Sprintf("v%d", sequence%2)).Scan(&count); e != nil {
			return e
		}
		if count != size {
			return fmt.Errorf("update persisted %d, want %d", count, size)
		}
		return nil
	}
	if len(rows) != size {
		return fmt.Errorf("batch shape mismatch: %d", len(rows))
	}
	prefix := fmt.Sprintf("batch-%d-", sequence)
	if op == "upsert" {
		prefix = "seed-"
	}
	rs, e := db.Query("SELECT id,name,parent_id,status FROM nodes WHERE name LIKE ?", prefix+"%")
	if e != nil {
		return e
	}
	defer rs.Close()
	stored := map[string]node{}
	for rs.Next() {
		var n node
		if e = rs.Scan(&n.ID, &n.Name, &n.ParentID, &n.Status); e != nil {
			return e
		}
		stored[n.Name] = n
	}
	if e = rs.Err(); e != nil {
		return e
	}
	if op != "upsert" && len(stored) != size {
		return fmt.Errorf("expected %d persisted rows, found %d", size, len(stored))
	}
	for i, n := range rows {
		expectedName := fmt.Sprintf("batch-%d-%d", sequence, i)
		if op == "upsert" {
			expectedName = fmt.Sprintf("seed-%d", i+1)
		}
		if n.Name != expectedName || n.Status != fmt.Sprintf("v%d", sequence%2) {
			return fmt.Errorf("unexpected batch value at %d", i)
		}
		got, ok := stored[n.Name]
		if !ok || got.Status != n.Status {
			return fmt.Errorf("persisted values differ for %s", n.Name)
		}
		if (op == "upsert" && (got.ID != int64(i+1) || got.ParentID != -1)) || (op != "upsert" && got.ParentID != 0) {
			return fmt.Errorf("parent mismatch")
		}
		if op == "insert_keys" {
			if n.ID <= 0 || got.ID != n.ID {
				return fmt.Errorf("generated key mismatch for %s", n.Name)
			}
		}
		if op == "insert_no_keys" && n.ID != 0 {
			return fmt.Errorf("no-key operation assigned key")
		}
	}
	return nil
}

// summarize calculates a nearest-rank p95 from observed operation durations.
func summarize(r *result, durations []int64, total time.Duration) {
	slices.Sort(durations)
	r.P95NS = durations[int(math.Ceil(.95*float64(len(durations))))-1]
	r.NSPerOp = float64(total.Nanoseconds()) / float64(r.Operations)
	r.Throughput = float64(r.Operations) / total.Seconds()
	r.Verified = true
}

// measure runs independent samples and verifies complete outputs outside timed calls.
func measure(workload, api string, size, workers, samples, iterations int) (result, error) {
	r := result{Workload: workload, Client: api, BatchSize: size, Workers: workers, PoolSize: workers, Samples: samples, Strategy: "typed model query"}
	if api != "orm" {
		r.Strategy = "database/sql SQL"
	}
	if api == "orm_sql" {
		r.Strategy = "ormgen v0.6.1 typed named SQL; ORM session execution"
	}
	if api == "sqlc" {
		r.Strategy = "sqlc v1.31.1 generated SQL"
	}
	write := workload == "insert_keys" || workload == "insert_no_keys" || workload == "upsert" || workload == "update"
	if write && workload != "update" && api != "orm" {
		r.Strategy += "; JSON-to-row batch, encoding included"
	}
	if workload == "upsert" && api == "orm" {
		r.Strategy = "Typed model upsert with one execution per input row in one transaction"
	} else if write && workload != "update" && api == "orm" {
		r.Strategy += "; public batch API and internal chunking"
	}
	var durations []int64
	var elapsed time.Duration
	ctx := context.Background()
	for sample := range samples {
		pool, cleanup, e := fixture(workers)
		if e != nil {
			return r, e
		}
		c := newClient(api, pool)
		if workload == "pool_find" || workload == "pool_mixed" {
			totalOps := iterations * workers
			latencies := make([]int64, totalOps)
			outputs := make([]node, totalOps)
			errs := make([]error, workers)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for worker := range workers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for i := range iterations {
						id := int64((worker*iterations+i)%1000 + 1)
						writeOp := workload == "pool_mixed" && i%10 == 0
						before := time.Now()
						var n node
						var err error
						if writeOp {
							err = c.updateOne(ctx, int64(worker+1), fmt.Sprintf("mixed-%d", i))
						} else {
							n, err = c.find(ctx, id)
						}
						latencies[worker*iterations+i] = time.Since(before).Nanoseconds()
						if err != nil {
							errs[worker] = err
							return
						}
						outputs[worker*iterations+i] = n
					}
				}()
			}
			before := time.Now()
			close(start)
			wg.Wait()
			span := time.Since(before)
			if workload == "pool_mixed" {
				for worker := range workers {
					var status string
					err := pool.QueryRow("SELECT status FROM nodes WHERE id=?", worker+1).Scan(&status)
					want := fmt.Sprintf("mixed-%d", ((iterations-1)/10)*10)
					if err != nil || status != want {
						cleanup()
						return r, fmt.Errorf("mixed persisted status %q, want %q: %v", status, want, err)
					}
				}
			}
			cleanup()
			writes := 0
			if workload == "pool_mixed" {
				writes = ((iterations + 9) / 10) * workers
			}
			r.WriteOperations += writes
			r.ReadOperations += totalOps - writes
			for _, err := range errs {
				if err != nil {
					return r, err
				}
			}
			for worker := range workers {
				for i := range iterations {
					id := int64((worker*iterations+i)%1000 + 1)
					if workload == "pool_mixed" && i%10 == 0 {
						r.Checksum += int64(worker + 1)
						continue
					}
					n := outputs[worker*iterations+i]
					if n.ID != id || n.Name != fmt.Sprintf("seed-%d", id) || n.ParentID != -1 {
						return r, fmt.Errorf("concurrent row mismatch")
					}
					if workload == "pool_find" && n.Status != "ready" {
						return r, fmt.Errorf("concurrent status mismatch")
					}
					r.Checksum += n.ID
				}
			}
			durations = append(durations, latencies...)
			elapsed += span
			r.Operations += totalOps
			r.SampleNSPerOp = append(r.SampleNSPerOp, float64(span.Nanoseconds())/float64(totalOps))
			continue
		}
		var sampleElapsed time.Duration
		for i := range iterations {
			sequence := sample*iterations + i
			var rows []node
			var n node
			var ps []projection
			var roots []node
			before := time.Now()
			switch {
			case write:
				rows, e = c.batch(ctx, workload, size, sequence)
			case workload == "relationship_many_to_many":
				roots, e = c.many(ctx)
			case workload == "projection":
				ps, e = c.project(ctx, 1003)
			default:
				id := int64(1001)
				if workload == "relationship_skew_three_levels" {
					id = 1002
				}
				if workload == "relationship_large_three_levels" {
					id = 1003
				}
				n, e = c.graph(ctx, id)
			}
			duration := time.Since(before)
			if e != nil {
				cleanup()
				return r, e
			}
			durations = append(durations, duration.Nanoseconds())
			sampleElapsed += duration
			r.Operations++
			if write {
				r.WriteOperations++
				e = verifyBatch(pool, workload, size, sequence, rows)
				r.Checksum += int64(size)
			} else if workload == "relationship_many_to_many" {
				if len(roots) != 2 || len(roots[0].Targets) != 128 || len(roots[1].Targets) != 192 {
					e = fmt.Errorf("many-to-many shape mismatch")
				} else {
					for _, root := range roots {
						r.Checksum += graphChecksum(root)
						for _, target := range root.Targets {
							if (root.ID == 1002 && (target.ID < 1 || target.ID > 128)) || (root.ID == 1003 && (target.ID < 64 || target.ID > 255)) {
								e = fmt.Errorf("incorrect many-to-many membership")
							}
						}
					}
				}
			} else if workload == "projection" {
				if len(ps) != 1000 {
					e = fmt.Errorf("projection has %d rows", len(ps))
				}
				expected, err := newClient("sql", pool).project(ctx, 1003)
				if err != nil {
					e = err
				} else if !slices.Equal(expected, ps) {
					e = fmt.Errorf("projection values differ")
				}
				for _, p := range ps {
					r.Checksum += p.ID + int64(len(p.Name))
				}
			} else {
				r.Checksum += graphChecksum(n)
				{
					expectedID := map[string]int64{"relationship_empty": 1001, "relationship_skew_three_levels": 1002, "relationship_large_three_levels": 1003}[workload]
					oracle, err := newClient("sql", pool).graph(ctx, expectedID)
					if err != nil {
						e = err
					} else if !equalGraph(oracle, n) {
						e = fmt.Errorf("relationship checksum mismatch")
					}
					if workload == "relationship_empty" && len(n.Children) != 0 {
						e = fmt.Errorf("empty relationship nonempty")
					}
					if workload == "relationship_skew_three_levels" && (len(n.Children) != 128 || len(n.Children[0].Children) != 256) {
						e = fmt.Errorf("skew shape mismatch")
					}
					if workload == "relationship_large_three_levels" && len(n.Children) != 1000 {
						e = fmt.Errorf("large shape mismatch")
					}
				}
			}
			if e != nil {
				cleanup()
				return r, e
			}
			if !write {
				r.ReadOperations++
			}
		}
		cleanup()
		elapsed += sampleElapsed
		r.SampleNSPerOp = append(r.SampleNSPerOp, float64(sampleElapsed.Nanoseconds())/float64(iterations))
	}
	summarize(&r, durations, elapsed)
	return r, nil
}

// run produces a self-describing report and stops on any failed verification.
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
		"sqlc":                  "v1.31.1",
		"ormgen":                "v0.6.1",
	}
	modules := map[string]string{
		"goforj.dev/orm":              "orm",
		"github.com/mattn/go-sqlite3": "sqlite_driver",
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
			"SQLite file-backed local temporary database; WAL, synchronous NORMAL, busy timeout 5000ms. Database creation and fixture seeding excluded.",
			"Samples use independent fixtures; pools are fully opened before timing; each operation includes client query construction, input allocation, JSON encoding where used, execution, and write commit. Write APIs are atomic per batch; reads run without explicit transaction.",
			"SQL, sqlc and orm_sql use JSON-to-row SQL for batch inserts and upserts. The ORM batches inserts and executes one upsert per row. The timings include each client’s full workload.",
			"orm_sql calls the actual ormgen-generated SQL methods from the same authoritative statements.sql used by sqlc. SQLStatement execution includes ORM transaction policy for writes. The orm client separately exercises typed fluent models and native relationships.",
			"Generated-key cases verify every key against persisted name; no-key cases verify values and absent key assignment. All persistence verification is outside timing.",
			"Relationship cases fully materialize root, children, and grandchildren. SQL, sqlc, and orm_sql manually assemble batched results; ORM uses a typed self-relationship. Projection returns only id and name.",
			"Sequential ns/op and throughput exclude correctness checks between operations. Concurrent throughput uses wall-clock time for all workers; p95 uses individual operation latency including pool wait. Samples contain untrimmed measurements, without significance claims.",
			"Mixed pool traffic updates one worker-owned row on the first of each ten operations, and reads on the others. Short samples may have a different write fraction, recorded by read_operations and write_operations. No client-level retries; busy_timeout is verified on every pre-opened connection.",
			"Many-to-many loads two parents with 128 and 192 memberships, sharing 65 targets. ORM uses its pivot path; SQL, sqlc, and orm_sql use a joined target query and manual attachment.",
			"Operation count means batches for batch workloads, complete graphs for relationships, or one query for pool reads. Convert batch throughput to rows/s by multiplying by batch_size.",
			"A single smoke preflight validates the entire fixture and all client outputs before measurement. There is no per-case warmup; initial query compilation is included. Client order rotates between workloads, but this runner does not isolate operating-system cache, CPU temperature, or background activity. Short runs are smoke checks only.",
		}, Unsupported: []string{"No allocation or RSS comparison is made by this runner.", "Remote databases, explicit retry policies, and concurrent multi-statement transactions are not measured."}}
	if e := preflight(); e != nil {
		return r, fmt.Errorf("preflight: %w", e)
	}
	index := 0
	add := func(workload string, size, workers int) error {
		apis := []string{"orm", "orm_sql", "sqlc", "sql"}
		for j := range len(apis) {
			api := apis[(index+j)%len(apis)]
			res, e := measure(workload, api, size, workers, samples, iterations)
			if e != nil {
				return fmt.Errorf("%s/%s: %w", workload, api, e)
			}
			r.Results = append(r.Results, res)
		}
		index++
		return nil
	}
	for _, size := range []int{100, 1000} {
		for _, op := range []string{"insert_keys", "insert_no_keys", "upsert", "update"} {
			if e := add(op, size, 1); e != nil {
				return r, e
			}
		}
	}
	for _, op := range []string{"relationship_empty", "relationship_skew_three_levels", "relationship_large_three_levels", "relationship_many_to_many", "projection"} {
		if e := add(op, 0, 1); e != nil {
			return r, e
		}
	}
	for _, workers := range []int{1, 4, 8} {
		for _, op := range []string{"pool_find", "pool_mixed"} {
			if e := add(op, 1, workers); e != nil {
				return r, e
			}
		}
	}
	return r, nil
}

// main writes the complete report atomically after all verification succeeds.
func main() {
	samples := flag.Int("samples", 5, "independent samples per result")
	iterations := flag.Int("iterations", 20, "operations per sample per worker")
	out := flag.String("out", "report.json", "JSON report path, or - for stdout")
	flag.Parse()
	if *samples < 1 || *iterations < 1 {
		fmt.Fprintln(os.Stderr, "samples and iterations must be positive")
		os.Exit(1)
	}
	r, e := run(*samples, *iterations)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	data, e := json.MarshalIndent(r, "", "  ")
	if e != nil {
		panic(e)
	}
	data = append(data, '\n')
	if *out == "-" {
		os.Stdout.Write(data)
		return
	}
	tmp := *out + ".tmp"
	if e = os.WriteFile(tmp, data, 0644); e == nil {
		e = os.Rename(tmp, *out)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
