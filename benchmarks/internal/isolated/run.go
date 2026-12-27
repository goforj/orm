package isolated

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const packagePath = "goforj.dev/orm"

// Run builds the fixed harness and records isolated samples beneath /tmp.
func Run(ctx context.Context, root string, args []string) error {
	flags := flag.NewFlagSet("bench", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	base := flags.String("base", "", "base revision")
	current := flags.String("current", "", "current revision")
	check := flags.Bool("check", false, "fail on sustained native regressions")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	if *current != "" && *base == "" {
		return fmt.Errorf("--current requires --base")
	}
	count, err := strconv.Atoi(environment("SAMPLES", "5"))
	if err != nil {
		return err
	}
	cpu, err := strconv.Atoi(environment("BENCHCPU", "4"))
	if err != nil {
		return err
	}
	duration := environment("BENCHTIME", "250ms")
	if count < 1 || cpu < 1 {
		return fmt.Errorf("SAMPLES and BENCHCPU must be positive")
	}
	if *check && (*base == "" || count < 10 || strings.HasSuffix(duration, "x")) {
		return fmt.Errorf("--check requires --base, SAMPLES >= 10 and a timed BENCHTIME")
	}
	env := append(os.Environ(), "GOWORK=off")
	refs := map[string]string{"current": ""}
	labels := []string{"current"}
	for _, item := range []struct{ label, ref string }{{"current", *current}, {"base", *base}} {
		if item.ref != "" {
			hash, err := output(ctx, root, env, "git", "rev-parse", "--verify", "--end-of-options", item.ref+"^{commit}")
			if err != nil {
				return err
			}
			refs[item.label] = hash
			if item.label == "base" {
				labels = append(labels, "base")
			}
		}
	}
	if *check && refs["base"] == refs["current"] {
		return fmt.Errorf("Choose different commits for the historical check")
	}
	dest, err := os.MkdirTemp("/tmp", "orm-bench.")
	if err != nil {
		return err
	}
	fmt.Println("Results", dest)
	head, err := output(ctx, root, env, "git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	status, err := output(ctx, root, env, "git", "status", "--porcelain")
	if err != nil {
		return err
	}
	if status != "" {
		head += " (working tree changes)"
	}
	version, err := output(ctx, root, env, "go", "version")
	if err != nil {
		return err
	}
	gorm, err := output(ctx, root, env, "go", "-C", filepath.Join(root, "benchmarks"), "list", "-m", "gorm.io/gorm")
	if err != nil {
		return err
	}
	revision := refs["current"]
	if revision == "" {
		revision = head
	}
	metadata := []string{"Current " + revision}
	if *base != "" {
		metadata = append(metadata, "Base "+refs["base"])
	}
	metadata = append(metadata, version, fmt.Sprintf("%d samples, %s per client case, one consumer compile per sample, GOMAXPROCS=%d", count, duration, cpu), gorm)
	if *current != "" {
		metadata = append(metadata, "Harness "+head)
	}
	runs := results{labels: labels, runs: map[string][]sample{}}
	err = collect(ctx, root, dest, env, refs, &runs, count, cpu, duration)
	if err != nil {
		return err
	}
	log, err := os.ReadFile(filepath.Join(dest, "current-1.txt"))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(log), "\n") {
		if strings.HasPrefix(line, "cpu: ") {
			metadata = append(metadata, line[5:])
			break
		}
	}
	for _, label := range labels {
		seconds := median(observations(runs.runs[label], consumer, "ns/op")) / 1e9
		size := median(observations(runs.runs[label], consumer, "archive-B"))
		metadata = append(metadata, fmt.Sprintf("Field-only consumer (%s) median %.3f s, %s archive bytes", label, seconds, grouped(fmt.Sprintf("%.0f", size))))
	}
	if err := os.WriteFile(filepath.Join(dest, "environment.txt"), []byte(strings.Join(metadata, "\n")+"\n"), 0600); err != nil {
		return err
	}
	if err := report(dest, metadata, runs); err != nil {
		return err
	}
	fmt.Println((&url.URL{Scheme: "file", Path: filepath.Join(dest, "index.html")}).String())
	if *check {
		failures, err := regressions(runs)
		if err != nil {
			return err
		}
		if len(failures) > 0 {
			return errors.New(strings.Join(failures, "\n"))
		}
		fmt.Println("Native regression checks passed")
	}
	return nil
}

// environment distinguishes an absent setting from an explicitly empty setting.
func environment(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

// output captures command metadata without hiding command failures.
func output(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	var buf bytes.Buffer
	if err := command(ctx, dir, env, nil, &buf, name, args...); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// command keeps child diagnostics visible and applies the isolated environment.
func command(ctx context.Context, dir string, env []string, input io.Reader, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = input
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// copyFile preserves source text while allowing historical import rewrites.
func copyFile(from, to string, rewrite func(string) string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if rewrite != nil {
		data = []byte(rewrite(string(data)))
	}
	return os.WriteFile(to, data, 0600)
}

// build pins the harness and dependencies while selecting a native revision.
func build(ctx context.Context, root, tmp, label, ref string, env []string) (string, error) {
	src := filepath.Join(tmp, label)
	if err := os.MkdirAll(src, 0700); err != nil {
		return "", err
	}
	runtime := root
	if ref != "" {
		runtime = filepath.Join(src, "repo")
		if err := os.Mkdir(runtime, 0700); err != nil {
			return "", err
		}
		var archive bytes.Buffer
		if err := command(ctx, root, env, nil, &archive, "git", "archive", ref); err != nil {
			return "", err
		}
		if err := command(ctx, root, env, &archive, os.Stdout, "tar", "-xf", "-", "-C", runtime); err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(runtime, "native", "go.mod")); err == nil {
			runtime = filepath.Join(runtime, "native")
		}
	}
	data, err := os.ReadFile(filepath.Join(runtime, "go.mod"))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(strings.SplitN(string(data), "\n", 2)[0])
	if len(fields) < 2 {
		return "", fmt.Errorf("missing module declaration in %s", runtime)
	}
	module := fields[1]
	rewrite := func(text string) string {
		if module != packagePath {
			text = strings.ReplaceAll(text, `"`+packagePath+`"`, `orm "`+module+`"`)
			text = strings.ReplaceAll(text, `"`+packagePath+`/dashboard"`, `"`+module+`/dashboard"`)
		}
		return text
	}
	harness := filepath.Join(root, "benchmarks")
	paths, err := filepath.Glob(filepath.Join(harness, "isolated", "*.go"))
	if err != nil {
		return "", err
	}
	for _, path := range paths {
		if err := copyFile(path, filepath.Join(src, filepath.Base(path)), rewrite); err != nil {
			return "", err
		}
	}
	consumerDir := filepath.Join(src, "contract", "testdata", "consumer")
	if err := os.MkdirAll(consumerDir, 0700); err != nil {
		return "", err
	}
	if err := copyFile(filepath.Join(harness, "contract", "compile_test.go"), filepath.Join(src, "contract", "compile_test.go"), nil); err != nil {
		return "", err
	}
	if err := copyFile(filepath.Join(harness, "contract", "testdata", "consumer", "id.go"), filepath.Join(consumerDir, "id.go"), func(text string) string {
		return strings.ReplaceAll(text, `"`+packagePath+`/dashboard"`, `"`+module+`/dashboard"`)
	}); err != nil {
		return "", err
	}
	data, err = os.ReadFile(filepath.Join(harness, "go.mod"))
	if err != nil {
		return "", err
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if !strings.Contains(line, packagePath) || strings.HasPrefix(line, "module ") {
			lines = append(lines, line)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		return "", err
	}
	if err := copyFile(filepath.Join(harness, "go.sum"), filepath.Join(src, "go.sum"), nil); err != nil {
		return "", err
	}
	if err := command(ctx, src, env, nil, os.Stdout, "go", "mod", "edit", "-require="+module+"@v0.0.0", "-replace="+module+"="+runtime); err != nil {
		return "", err
	}
	binary := filepath.Join(tmp, label+".test")
	if err := command(ctx, src, env, nil, os.Stdout, "go", "test", "-mod=readonly", "-c", "-o", binary, "."); err != nil {
		return "", err
	}
	if err := command(ctx, src, env, nil, os.Stdout, binary); err != nil {
		return "", err
	}
	return binary, nil
}

// collect alternates runtime order and preserves paired sample numbers.
func collect(ctx context.Context, root, dest string, env []string, refs map[string]string, runs *results, count, cpu int, duration string) error {
	tmp, err := os.MkdirTemp("/tmp", "")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	binaries := map[string]string{}
	for _, label := range runs.labels {
		binary, err := build(ctx, root, tmp, label, refs[label], env)
		if err != nil {
			return err
		}
		binaries[label] = binary
	}
	var keys map[string]measurement
	for i := 0; i < count; i++ {
		for j := range runs.labels {
			index := j
			if i%2 != 0 {
				index = len(runs.labels) - 1 - j
			}
			label := runs.labels[index]
			fmt.Printf("%s %d/%d\n", label, i+1, count)
			path := filepath.Join(dest, fmt.Sprintf("%s-%d.txt", label, i+1))
			sampleEnv := append(append([]string(nil), env...), fmt.Sprintf("ORM_BENCH_REVERSE=%d", i%2))
			if err := record(ctx, tmp, path, sampleEnv, binaries[label], "-test.run=^$", "-test.bench=.", "-test.benchtime="+duration, fmt.Sprintf("-test.cpu=%d", cpu), "-test.benchmem"); err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rows, err := parse(string(data))
			if err != nil {
				return err
			}
			compilePath := filepath.Join(dest, fmt.Sprintf("%s-%d-compile.txt", label, i+1))
			compileEnv := append(append([]string(nil), env...), fmt.Sprintf("GOMAXPROCS=%d", cpu))
			if err := record(ctx, filepath.Join(tmp, label), compilePath, compileEnv, "go", "test", "-mod=readonly", "-run=^$", "-bench=^Benchmark"+consumer+"$", "-benchtime=1x", "-count=1", "./contract"); err != nil {
				return err
			}
			data, err = os.ReadFile(compilePath)
			if err != nil {
				return err
			}
			compileRows, err := parse(string(data))
			if err != nil {
				return err
			}
			compileRow, ok := compileRows.rows[consumer]
			if !ok {
				return fmt.Errorf("missing %s", consumer)
			}
			if _, exists := rows.rows[consumer]; !exists {
				rows.keys = append(rows.keys, consumer)
			}
			rows.rows[consumer] = compileRow
			if keys != nil {
				if len(keys) != len(rows.rows) {
					return fmt.Errorf("Workloads differ between runs")
				}
				for key := range keys {
					if _, ok := rows.rows[key]; !ok {
						return fmt.Errorf("Workloads differ between runs")
					}
				}
			}
			keys = rows.rows
			runs.runs[label] = append(runs.runs[label], rows)
		}
	}
	return nil
}

// record closes the raw log before parsing so failed commands retain diagnostics.
func record(ctx context.Context, dir, path string, env []string, name string, args ...string) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	runErr := command(ctx, dir, env, nil, file, name, args...)
	closeErr := file.Close()
	if runErr != nil {
		return runErr
	}
	return closeErr
}
