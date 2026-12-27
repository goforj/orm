// Package supplement collects verified Database page reports and paired release history.
package supplement

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// runner keeps subprocess execution replaceable for database-independent checks.
type runner struct {
	root    string
	command func(dir string, args ...string) (string, error)
}

// Run collects all reports before replacing the published supplemental files.
func Run(ctx context.Context, root string, args []string) error {
	r := runner{root: root, command: func(dir string, args ...string) (string, error) { return command(ctx, dir, args...) }}
	return r.run(args)
}

// command captures Git output while allowing benchmark progress to reach the terminal.
func command(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Stderr = os.Stderr
	if args[0] == "go" {
		cmd.Stdout = os.Stdout
		return "", cmd.Run()
	}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// options accepts the positional output directory on either side of --history.
func options(root string, args []string) (string, string, error) {
	history := filepath.Join(root, "benchmarks", "isolated")
	output := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(os.Stdout, "Usage: supplement output [--history directory]\nCollect the Database page's supplemental reports without changing production.")
			return "", "", flag.ErrHelp
		case arg == "--history":
			i++
			if i == len(args) {
				return "", "", errors.New("--history requires a directory")
			}
			history = args[i]
		case strings.HasPrefix(arg, "--history="):
			history = strings.TrimPrefix(arg, "--history=")
		case strings.HasPrefix(arg, "-"):
			return "", "", fmt.Errorf("unknown option %s", arg)
		case output == "":
			output = arg
		default:
			return "", "", errors.New("expected one output directory")
		}
	}
	if output == "" {
		return "", "", errors.New("an output directory is required")
	}
	dest, err := filepath.Abs(output)
	return dest, history, err
}

// run stages complete reports so a failed measurement preserves existing files.
func (r runner) run(args []string) error {
	dest, source, err := options(r.root, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	history, err := r.history(source)
	if err != nil {
		return err
	}
	module, err := os.ReadFile(filepath.Join(r.root, "benchmarks", "models", "go.mod"))
	if err != nil {
		return err
	}
	pin := regexp.MustCompile(`(?m)^\s*goforj\.dev/orm (v[^\s]+)`).FindSubmatch(module)
	if pin == nil {
		return errors.New("benchmarks/models/go.mod needs a published ORM version")
	}
	tmp, err := os.MkdirTemp(dest, ".supplement-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	records := map[string]any{"history": history}
	for _, suite := range []string{"extended", "alternatives"} {
		report, err := r.collect(suite, tmp)
		if err != nil {
			return err
		}
		environment, ok := report["environment"].(map[string]any)
		if !ok || environment["orm"] != string(pin[1]) {
			return fmt.Errorf("Set the same published ORM version in %s and benchmarks/models", suite)
		}
		records[suite] = report
	}
	names := []string{"history", "extended", "alternatives"}
	for _, name := range names {
		data, err := json.MarshalIndent(records[name], "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, name+".json"), append(data, '\n'), 0644); err != nil {
			return err
		}
	}
	for _, name := range names {
		out := filepath.Join(dest, name+".json")
		if err := os.Rename(filepath.Join(tmp, name+".json"), out); err != nil {
			return err
		}
		fmt.Println("Wrote", out)
	}
	return nil
}

// git runs repository queries against the supplied project root.
func (r runner) git(args ...string) (string, error) {
	return r.command(r.root, append([]string{"git"}, args...)...)
}

// release excludes nested module tags when identifying an exact ORM release.
func (r runner) release(ref string) (string, error) {
	tags, err := r.git("tag", "--points-at", ref)
	if err != nil {
		return "", err
	}
	versions := []string{}
	pattern := regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	for _, tag := range strings.Split(tags, "\n") {
		if pattern.MatchString(tag) {
			versions = append(versions, tag)
		}
	}
	if len(versions) != 1 {
		return "", fmt.Errorf("Expected one ORM release tag for %s. Fetch tags before refreshing.", ref)
	}
	return versions[0], nil
}

// history keeps paired client runtime measurements separate from database timings.
func (r runner) history(source string) (map[string]any, error) {
	metadata, err := os.ReadFile(filepath.Join(source, "environment.txt"))
	if errors.Is(err, os.ErrNotExist) {
		metadata, err = os.ReadFile(filepath.Join(source, "RESULTS.md"))
		metadata = bytes.ReplaceAll(metadata, []byte("\n- "), []byte("\n"))
	}
	if err != nil {
		return nil, err
	}
	commits := map[string]string{}
	for _, match := range regexp.MustCompile(`(?m)^(Current|Base|Harness) ([0-9a-f]{40})$`).FindAllSubmatch(metadata, -1) {
		commits[string(match[1])] = string(match[2])
	}
	if len(commits) != 3 {
		return nil, errors.New("Release history needs two revisions and a committed harness")
	}
	settings := regexp.MustCompile(`(?m)^([0-9]+) samples,.+$`).FindSubmatch(metadata)
	if settings == nil {
		return nil, errors.New("Release history needs sample settings")
	}
	count, err := strconv.Atoi(string(settings[1]))
	if err != nil {
		return nil, err
	}
	if count < 5 {
		return nil, errors.New("Smoke runs cannot be published as release measurements")
	}
	versions := map[string]string{}
	for _, label := range []string{"base", "current"} {
		version, err := r.release(commits[strings.ToUpper(label[:1])+label[1:]])
		if err != nil {
			return nil, err
		}
		versions[label] = version
	}
	if versions["base"] == versions["current"] {
		return nil, errors.New("Expected distinct releases")
	}
	toolchain := regexp.MustCompile(`(?m)^go version (.+)$`).FindSubmatch(metadata)
	if toolchain == nil {
		return nil, errors.New("Release history needs a Go toolchain")
	}
	series, err := readSamples(filepath.Join(source, "samples.csv"), count)
	if err != nil {
		return nil, err
	}
	return map[string]any{"versions": versions, "commits": commits, "samples": count, "series": series,
		"metrics": []string{"ns/op", "B/op", "allocs/op"}, "toolchain": string(toolchain[1]), "settings": string(settings[0])}, nil
}

// readSamples rejects invalid, reordered, or incomplete native release pairs.
func readSamples(path string, count int) (map[string]map[string][][3]float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	columns := map[string]int{}
	for i, name := range header {
		columns[name] = i
	}
	for _, name := range []string{"version", "sample", "workload", "ns/op", "B/op", "allocs/op"} {
		if _, ok := columns[name]; !ok {
			return nil, fmt.Errorf("samples.csv needs column %s", name)
		}
	}
	pairs := map[string]map[string][][3]float64{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		workload := row[columns["workload"]]
		if !strings.HasSuffix(workload, "/native") {
			continue
		}
		name := strings.TrimSuffix(workload, "/native")
		version := row[columns["version"]]
		if version != "base" && version != "current" {
			return nil, fmt.Errorf("Invalid isolated measurement for %s", name)
		}
		if pairs[name] == nil {
			pairs[name] = map[string][][3]float64{"base": {}, "current": {}}
		}
		sample, err := strconv.Atoi(row[columns["sample"]])
		if err != nil || sample != len(pairs[name][version])+1 {
			return nil, fmt.Errorf("Invalid isolated measurement for %s", name)
		}
		var values [3]float64
		for i, metric := range []string{"ns/op", "B/op", "allocs/op"} {
			value, err := strconv.ParseFloat(row[columns[metric]], 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || (i == 0 && value == 0) {
				return nil, fmt.Errorf("Invalid isolated measurement for %s", name)
			}
			values[i] = value
		}
		pairs[name][version] = append(pairs[name][version], values)
	}
	if len(pairs) == 0 {
		return nil, errors.New("Incomplete paired release comparison")
	}
	for _, pair := range pairs {
		if len(pair["base"]) != count || len(pair["current"]) != count {
			return nil, errors.New("Incomplete paired release comparison")
		}
	}
	return pairs, nil
}

// collect records only verified measurements produced from unchanged committed sources.
func (r runner) collect(suite, dest string) (map[string]any, error) {
	revision, err := r.git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	statusArgs := []string{"status", "--porcelain", "--", "benchmarks/models/" + suite, "benchmarks/models/fixture.sql"}
	status, err := r.git(statusArgs...)
	if err != nil {
		return nil, err
	}
	if status != "" {
		return nil, fmt.Errorf("Commit %s inputs before recording results", suite)
	}
	out := filepath.Join(dest, suite+".json")
	args := []string{"go", "run", "-mod=readonly", ".", "-out", out}
	if suite == "extended" {
		args = append(args, "-samples", "8", "-iterations", "100")
	}
	if _, err := r.command(filepath.Join(r.root, "benchmarks", "models", suite), args...); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	var report map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&report); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("invalid trailing JSON in benchmark report")
	}
	results, ok := report["results"].([]any)
	if !ok || len(results) == 0 {
		return nil, fmt.Errorf("Unverified %s measurements", suite)
	}
	for _, result := range results {
		measurement, ok := result.(map[string]any)
		if !ok || measurement["verified"] != true {
			return nil, fmt.Errorf("Unverified %s measurements", suite)
		}
	}
	current, err := r.git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	status, err = r.git(statusArgs...)
	if err != nil {
		return nil, err
	}
	if current != revision || status != "" {
		return nil, errors.New("Benchmark sources changed during measurement")
	}
	report["revision"] = revision
	return report, nil
}
