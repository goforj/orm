package models

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

var compareCases = flag.String("compare", "", "comma-separated engine/operation/peer cases for a live worktree comparison")

type comparison struct {
	database, op, peer string
}

// parseComparisons requires the peer up front so the report never selects a rival after timing.
func parseComparisons(input string) ([]comparison, error) {
	var cases []comparison
	for item := range strings.SplitSeq(input, ",") {
		db, rest, _ := strings.Cut(item, "/")
		op, peer, _ := strings.Cut(rest, "/")
		c := comparison{db, op, peer}
		if _, ok := engines[db]; !ok || !slices.Contains(operations, op) || !slices.Contains([]string{"bun", "ent", "gorm", "laravel"}, peer) || slices.Contains(cases, c) {
			return nil, fmt.Errorf("expected unique engine/operation/peer cases, got %q", item)
		}
		cases = append(cases, c)
	}
	return cases, nil
}

// iterations allocates more turns to cheaper workloads while keeping every position balanced.
func (c comparison) iterations() int {
	if c.database != "sqlite" {
		switch c.op {
		case "insert", "update", "delete":
			return 120
		case "mixed":
			return 300
		}
	}
	return 600
}

// stageRuntime isolates the candidate from the benchmark module and unrelated checkout files.
func stageRuntime(root, dir string) (string, error) {
	files, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, f := range files {
		name := f.Name()
		if name != "go.mod" && name != "go.sum" && (!strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go")) {
			continue
		}
		if !f.Type().IsRegular() {
			return "", fmt.Errorf("expected regular runtime file %s", name)
		}
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(b))
		h.Write(b)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// buildComparison uses the pinned worker's toolchain, driver versions and client sources for both builds.
func buildComparison(ctx context.Context, cmd command, worker, dir string) (string, error) {
	if _, err := cmd(ctx, "cp", dir, worker+":/tmp/orm"); err != nil {
		return "", err
	}
	if _, err := cmd(ctx, "cp", "compare_test.go", worker+":/src/compare_test.go"); err != nil {
		return "", err
	}
	const script = `cd /src
go test -mod=readonly -tags libsqlite3 -c -o /tmp/compare.test .
cp go.mod /tmp/local.mod
cp go.sum /tmp/local.sum
go mod edit -modfile=/tmp/local.mod -replace=goforj.dev/orm=/tmp/orm
test "$(go list -mod=readonly -modfile=/tmp/local.mod -m -f '{{.Dir}}' goforj.dev/orm)" = /tmp/orm
go build -mod=readonly -modfile=/tmp/local.mod -tags libsqlite3 -o /tmp/worktree .
for binary in /usr/local/bin/models /tmp/worktree
do
    go version -m "$binary" > "$binary.modules"
    awk '$1=="dep" && $2!="goforj.dev/orm" {print}' "$binary.modules" > "$binary.pins"
done
diff /usr/local/bin/models.pins /tmp/worktree.pins >&2
go list -mod=readonly -m -f '{{if not .Replace}}{{.Version}}{{end}}' goforj.dev/orm`
	return cmd(ctx, "exec", "-e", "GOMAXPROCS=4", "-e", "GOWORK=off", "-e", "GOPROXY=off", worker, "sh", "-ec", script)
}

// TestModelComparison runs only on explicit request and never writes a publication snapshot.
func TestModelComparison(t *testing.T) {
	if *compareCases == "" {
		t.Skip("use make bench-model-compare CASES=postgres/count/bun")
	}
	cases, err := parseComparisons(*compareCases)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hash, err := stageRuntime(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Reserve the five-minute start deadline and both stop deadlines before the test runner exits.
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-7*time.Minute))
		defer cancel()
	}
	cmd := docker(filepath.Join(root, "benchmarks/models"))
	image, err := cmd(ctx, "build", "-q", ".")
	if err != nil {
		t.Fatal(err)
	}
	err = runComparisons(t, ctx, cmd, image, dir, hash, cases)
	if err != nil {
		t.Fatal(err)
	}
}

// runComparisons builds before timing and reuses each server for all its selected cases.
func runComparisons(t *testing.T, ctx context.Context, cmd command, image, dir, hash string, cases []comparison) error {
	return withContainer(ctx, cmd, []string{"none", image, "sleep", "infinity"}, func(worker string) error {
		version, err := buildComparison(ctx, cmd, worker, dir)
		if err != nil {
			return err
		}
		if version == "" {
			return fmt.Errorf("published client requires a pinned ORM release")
		}
		t.Logf("Published %s, worktree source SHA-256 %s, worker %s", version, hash, image)
		for _, target := range new(snapshot).targets() {
			var selected []comparison
			for _, c := range cases {
				if c.database == target.name {
					selected = append(selected, c)
				}
			}
			if len(selected) == 0 {
				continue
			}
			err := withServer(ctx, cmd, worker, target.name, func() error {
				exec := func(args ...string) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					return cmd(ctx, append([]string{"exec", "-e", "MODEL_ENGINE=" + target.name, worker}, args...)...)
				}
				for _, c := range selected {
					if err := c.compare(t, exec); err != nil {
						return fmt.Errorf("%s/%s/%s: %w", c.database, c.op, c.peer, err)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// compare records both SQL traces so a change to the work can be reviewed alongside the timings.
func (c comparison) compare(t *testing.T, exec execute) error {
	for _, binary := range []string{"models", "/tmp/worktree"} {
		trace, err := exec(binary, "trace", "orm", c.op)
		if err != nil {
			return err
		}
		t.Logf("%s/%s %s SQL %s", c.database, c.op, binary, trace)
	}
	var data [12]map[string]sample
	n := c.iterations()
	for r := range data {
		output, err := exec("env",
			fmt.Sprint("MODEL_COMPARE_ROUND=", r), "MODEL_COMPARE_OP="+c.op,
			fmt.Sprint("MODEL_COMPARE_N=", n), "MODEL_COMPARE_PEER="+c.peer,
			"/tmp/compare.test", "-test.run=^TestCompareRound$")
		if err != nil {
			return fmt.Errorf("round %d: %w", r+1, err)
		}
		data[r], err = c.decodeRound(output, r)
		if err != nil {
			return fmt.Errorf("round %d: %w", r+1, err)
		}
		for name, result := range data[r] {
			if result.Engine != data[0]["published"].Engine {
				return fmt.Errorf("round %d: server version changed for %s", r+1, name)
			}
		}
		t.Logf("%s/%s/%s round %d, totals for %d operations per client\n%s", c.database, c.op, c.peer, r+1, n, strings.TrimSuffix(output, "\nPASS"))
	}
	t.Logf("%s/%s/%s\n%s", c.database, c.op, c.peer, comparisonSummary(data, n, c.peer))
	return nil
}

// decodeRound rejects incomplete or reordered rounds before comparing verified timings.
func (c comparison) decodeRound(output string, round int) (map[string]sample, error) {
	lines := strings.Split(output, "\n")
	clients := [...]string{"published", "worktree", "raw", c.peer}
	if len(lines) != len(clients)+1 || lines[len(clients)] != "PASS" {
		return nil, fmt.Errorf("incomplete comparison round: %s", output)
	}
	expected := expectedResults(c.iterations())[c.op]
	values := make(map[string]sample, len(clients))
	for i, offset := range []int{0, 1, 3, 2} {
		name, body, _ := strings.Cut(lines[i], " ")
		if name != clients[(round+offset)%4] {
			return nil, fmt.Errorf("unexpected client %q in slot %d", name, i)
		}
		fields, _, err := decodeRequiredFields([]byte(body), c.op)
		if err != nil || len(fields) != 1 {
			return nil, fmt.Errorf("%s invalid workload: %s", name, body)
		}
		raw := fields[c.op]
		metrics, _, err := decodeRequiredFields(raw, "ns", "allocs", "bytes", "sum", "state", "engine")
		if err != nil || len(metrics) != 6 {
			return nil, fmt.Errorf("%s invalid sample: %s", name, raw)
		}
		type measurement sample
		var m measurement
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		if !engines[c.database].version.MatchString(m.Engine) {
			return nil, fmt.Errorf("%s unexpected server %q", name, m.Engine)
		}
		if err := verifySample(sample(m), expected, name); err != nil {
			return nil, err
		}
		m.Position = i
		values[name] = sample(m)
	}
	return values, nil
}
