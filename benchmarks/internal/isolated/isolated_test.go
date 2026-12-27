package isolated

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParse validates complete samples, interrupted output, and compiler metrics.
func TestParse(t *testing.T) {
	row := "BenchmarkDispatch/lookup/gorm-4 100 12.5 ns/op 8 B/op 1 allocs/op"
	want, err := parse(row + "\nPASS")
	if err != nil {
		t.Fatal(err)
	}
	interrupted := strings.Replace(row, " 100", "\r\nSLOW SQL >= 200ms\nSELECT 1\n 100", 1)
	got, err := parse(interrupted + "\nPASS")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, extra := range []string{"BenchmarkOther", "BenchmarkOther\n" + row, row, "BenchmarkOther 1 2 ns/op", "BenchmarkParallel/lookup 1 2 ns/op 8 B/op 1 allocs/op", strings.ReplaceAll(row, "Dispatch", "Other") + " 3", "BenchmarkOther 1 invalid ns/op 8 B/op 1 allocs/op", "BenchmarkOther nope 1 ns/op 8 B/op 1 allocs/op", "Benchmark"} {
		if _, err := parse(row + "\n" + extra + "\nPASS"); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
	for _, log := range []string{row, "PASS"} {
		if _, err := parse(log); err == nil {
			t.Errorf("accepted %s", log)
		}
	}
	compile := "BenchmarkCompileConsumer-4 1 850000000 ns/op 23000000 archive-B"
	got, err = parse(compile + "\nPASS")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.rows[consumer], measurement{"iterations": 1, "ns/op": 850000000, "archive-B": 23000000}) {
		t.Fatal(got)
	}
	for _, invalid := range []string{strings.ReplaceAll(compile, "archive-B", "B/op"), strings.ReplaceAll(compile, "ns/op", "seconds"), strings.ReplaceAll(compile, " 1 ", " 2 ")} {
		if _, err := parse(invalid + "\nPASS"); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

// repeated supplies matching observations for deterministic regression checks.
func repeated(value float64, n int) []float64 {
	values := make([]float64, n)
	for i := range values {
		values[i] = value
	}
	return values
}

// benchmarkSamples supplies independent rows for paired regression cases.
func benchmarkSamples(times []float64, size, allocs float64, key string) []sample {
	var samples []sample
	for _, value := range times {
		samples = append(samples, sample{keys: []string{key}, rows: map[string]measurement{key: {"ns/op": value, "B/op": size, "allocs/op": allocs}}})
	}
	return samples
}

// regressionRuns provides both labels required by regression checks.
func regressionRuns(base, current []sample) results {
	return results{labels: []string{"current", "base"}, runs: map[string][]sample{"base": base, "current": current}}
}

// TestRegressionBudgets distinguishes sustained time and memory increases from noise.
func TestRegressionBudgets(t *testing.T) {
	base := benchmarkSamples(repeated(100, 10), 100, 4, "Build/filter/native")
	for _, test := range []struct {
		times []float64
		count int
	}{{repeated(130, 10), 1}, {append(repeated(200, 5), repeated(100, 5)...), 0}, {repeated(109, 10), 0}, {repeated(110, 10), 0}} {
		failures, err := regressions(regressionRuns(base, benchmarkSamples(test.times, 100, 4, "Build/filter/native")))
		if err != nil {
			t.Fatal(err)
		}
		if len(failures) != test.count {
			t.Fatalf("got %v", failures)
		}
		if test.count > 0 && !strings.Contains(failures[0], "10/10") {
			t.Fatal(failures)
		}
	}
	for _, test := range []struct {
		key   string
		count int
	}{{"Read/small/native", 2}, {"Parallel/read/native", 0}} {
		failures, err := regressions(regressionRuns(benchmarkSamples(repeated(100, 10), 100, 4, test.key), benchmarkSamples(repeated(99, 10), 128, 5, test.key)))
		if err != nil {
			t.Fatal(err)
		}
		if len(failures) != test.count {
			t.Fatal(failures)
		}
	}
	for _, times := range [][]float64{{1}, repeated(math.NaN(), 10), repeated(-1, 10), repeated(math.Inf(1), 10)} {
		if _, err := regressions(regressionRuns(base, benchmarkSamples(times, 100, 4, "Build/filter/native"))); err == nil {
			t.Errorf("accepted %v", times)
		}
	}
	gorm := benchmarkSamples(repeated(1, 10), 100, 4, "Read/small/gorm")
	if _, err := regressions(regressionRuns(gorm, gorm)); err == nil {
		t.Error("accepted no native measurements")
	}
	current := benchmarkSamples(repeated(100, 10), 100, 4, "Build/filter/native")
	delete(current[0].rows["Build/filter/native"], "B/op")
	if _, err := regressions(regressionRuns(base, current)); err == nil {
		t.Error("accepted missing metric")
	}
}

// consumerSamples adds compile observations to a complete native suite.
func consumerSamples(time, size float64) []sample {
	samples := benchmarkSamples(repeated(100, 10), 100, 4, "Build/filter/native")
	for i := range samples {
		samples[i].keys = append(samples[i].keys, consumer)
		samples[i].rows[consumer] = measurement{"ns/op": time, "archive-B": size}
	}
	return samples
}

// TestConsumerBudgets checks compile time and archive growth including invalid values.
func TestConsumerBudgets(t *testing.T) {
	base := consumerSamples(100, 1000)
	for _, test := range []struct {
		time, size float64
		count      int
	}{{110, 1020, 0}, {111, 1021, 2}} {
		failures, err := regressions(regressionRuns(base, consumerSamples(test.time, test.size)))
		if err != nil {
			t.Fatal(err)
		}
		if len(failures) != test.count {
			t.Fatal(failures)
		}
		if test.count > 0 && (!strings.Contains(failures[0], "10/10") || !strings.Contains(failures[1], "archive-B")) {
			t.Fatal(failures)
		}
	}
	for _, test := range []struct{ time, size float64 }{{0, 1000}, {100, 0}, {100, math.NaN()}} {
		if _, err := regressions(regressionRuns(base, consumerSamples(test.time, test.size))); err == nil {
			t.Errorf("accepted %+v", test)
		}
	}
}

// TestRunValidation checks invalid CLI and environment settings before subprocesses.
func TestRunValidation(t *testing.T) {
	t.Setenv("SAMPLES", "5")
	t.Setenv("BENCHCPU", "4")
	t.Setenv("BENCHTIME", "250ms")
	for _, args := range [][]string{{"--current", "HEAD"}, {"--unknown"}, {"extra"}, {"--check"}, {"--base", "HEAD", "--check"}} {
		if err := Run(t.Context(), t.TempDir(), args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := Run(t.Context(), t.TempDir(), []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []struct{ key, value string }{{"SAMPLES", "0"}, {"BENCHCPU", "0"}, {"SAMPLES", "invalid"}, {"BENCHCPU", "invalid"}, {"SAMPLES", ""}} {
		t.Run(setting.key+setting.value, func(t *testing.T) {
			t.Setenv(setting.key, setting.value)
			if err := Run(t.Context(), t.TempDir(), nil); err == nil {
				t.Fatal("accepted environment")
			}
		})
	}
	t.Setenv("SAMPLES", "10")
	t.Setenv("BENCHTIME", "1x")
	if err := Run(t.Context(), t.TempDir(), []string{"--base", "HEAD", "--check"}); err == nil {
		t.Fatal("accepted iteration-based check")
	}
}

// reportRuns supplies all report columns and metrics with predictable paired wins.
func reportRuns() results {
	runs := results{labels: []string{"current", "base"}, runs: map[string][]sample{}}
	for _, label := range runs.labels {
		for i := 0; i < 2; i++ {
			row := sample{rows: map[string]measurement{}}
			for _, group := range []string{"Dispatch/lookup", "Build/filter", "Read/flat10", "Read/flat2", "Parallel/read"} {
				for _, api := range []string{"sql", "gorm", "native"} {
					key := group + "/" + api
					value := float64(100 + i*10)
					if api == "gorm" || label == "base" {
						value *= 2
					}
					row.keys = append(row.keys, key)
					row.rows[key] = measurement{"iterations": 100, "ns/op": value, "B/op": 8, "allocs/op": 1, "ops/s": 1000, "GC/Mop": 2, "pause-ns/op": 3}
				}
			}
			row.keys = append(row.keys, consumer)
			row.rows[consumer] = measurement{"iterations": 1, "ns/op": 850000000, "archive-B": 23000000}
			runs.runs[label] = append(runs.runs[label], row)
		}
	}
	return runs
}

// TestReports checks escaping, numeric case sorting, and ordered CSV observations.
func TestReports(t *testing.T) {
	dest := t.TempDir()
	if err := report(dest, []string{`Current <tag> & "quoted"`}, reportRuns()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"samples.csv", "summary.md", "index.html"} {
		data, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		switch name {
		case "samples.csv":
			if !strings.Contains(text, "current,1,Dispatch/lookup/sql,100,100.0,8.0,1.0,1000.0,2.0,3.0,\r\n") {
				t.Fatal(text)
			}
			if strings.Index(text, "current,2,") > strings.Index(text, "base,1,") {
				t.Error("lost label ordering")
			}
		case "summary.md":
			if !strings.Contains(text, "| Dispatch/lookup | 105.0 | 210.0 | 105.0 | 210.0 | 2/2 | 1 / 1 |") {
				t.Fatal(text)
			}
		case "index.html":
			for _, needle := range []string{"&lt;tag&gt; &amp; &quot;quoted&quot;", "samples.csv", "summary.md", "GC/Mop", "pause-ns/op", "-50.0%", "Faster in 2/2", "Base native"} {
				if !strings.Contains(text, needle) {
					t.Errorf("missing %s", needle)
				}
			}
			if strings.Index(text, "<tr><th>flat2</th>") > strings.Index(text, "<tr><th>flat10</th>") {
				t.Error("non-numeric workload ordering")
			}
		}
	}
	runs := reportRuns()
	runs.labels = []string{"current"}
	delete(runs.runs, "base")
	if err := report(dest, nil, runs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Base native") {
		t.Error("unexpected base column")
	}
}

// TestCSVNumbers preserves decimal notation and integer suffixes from legacy samples.
func TestCSVNumbers(t *testing.T) {
	for _, test := range []struct {
		value float64
		want  string
	}{
		{0, "0.0"}, {1000000, "1000000.0"}, {850000000, "850000000.0"}, {23000000, "23000000.0"},
		{0.0001, "0.0001"}, {0.00001, "1e-05"}, {1e16, "1e+16"}, {12.5, "12.5"},
		{math.NaN(), "nan"}, {math.Inf(1), "inf"}, {math.Inf(-1), "-inf"},
	} {
		if got := csvNumber(test.value); got != test.want {
			t.Errorf("csvNumber(%v) = %s, want %s", test.value, got, test.want)
		}
	}
}

// TestReportMissingPair rejects incomplete suites without panicking during rendering.
func TestReportMissingPair(t *testing.T) {
	runs := reportRuns()
	delete(runs.runs["current"][0].rows, "Dispatch/lookup/gorm")
	if err := report(t.TempDir(), nil, runs); err == nil || !strings.Contains(err.Error(), "missing paired GORM workload") {
		t.Fatalf("got %v", err)
	}
}
