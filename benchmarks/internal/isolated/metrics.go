// Package isolated runs comparable client benchmarks against native ORM revisions.
package isolated

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const consumer = "CompileConsumer"

var metrics = []string{"ns/op", "B/op", "allocs/op", "ops/s", "GC/Mop", "pause-ns/op"}
var compileMetrics = []string{"ns/op", "archive-B"}
var cpuSuffix = regexp.MustCompile(`-\d+$`)

type measurement map[string]float64
type sample struct {
	keys []string
	rows map[string]measurement
}
type results struct {
	labels []string
	runs   map[string][]sample
}

// parse retains workload order while rejecting incomplete and repeated samples.
func parse(log string) (sample, error) {
	result := sample{rows: map[string]measurement{}}
	pending := ""
	pass := false
	for _, line := range strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n") {
		fields := strings.Fields(line)
		if line == "PASS" {
			pass = true
		}
		if strings.HasPrefix(line, "Benchmark") {
			if pending != "" {
				return result, fmt.Errorf("Missing results for %s", pending)
			}
			if len(fields) == 1 {
				pending = fields[0]
				continue
			}
		} else if pending != "" && len(fields) >= 3 && digits(fields[0]) && fields[2] == "ns/op" {
			fields = append([]string{pending}, fields...)
			pending = ""
		} else {
			continue
		}
		if len(fields) < 2 || (len(fields)-2)%2 != 0 {
			return result, fmt.Errorf("%s", line)
		}
		key := cpuSuffix.ReplaceAllString(strings.TrimPrefix(fields[0], "Benchmark"), "")
		iterations, err := strconv.Atoi(fields[1])
		if err != nil {
			return result, err
		}
		row := measurement{"iterations": float64(iterations)}
		for i := 2; i < len(fields); i += 2 {
			value, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				return result, err
			}
			row[fields[i+1]] = value
		}
		required := metrics[:3]
		if strings.HasPrefix(key, "Parallel/") {
			required = metrics
		}
		if key == consumer {
			required = compileMetrics
			if iterations != 1 {
				return result, fmt.Errorf("Expected one compilation per sample")
			}
		}
		if _, exists := result.rows[key]; exists {
			return result, fmt.Errorf("%s", line)
		}
		for _, metric := range required {
			if _, exists := row[metric]; !exists {
				return result, fmt.Errorf("%s", line)
			}
		}
		result.keys = append(result.keys, key)
		result.rows[key] = row
	}
	if pending != "" || len(result.keys) == 0 || !pass {
		return result, fmt.Errorf("No complete benchmark run")
	}
	return result, nil
}

// digits recognizes Go's iteration counts without accepting signed values.
func digits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// median copies values because report ordering must retain paired observations.
func median(values []float64) float64 {
	values = append([]float64(nil), values...)
	sort.Float64s(values)
	n := len(values)
	if n%2 != 0 {
		return values[n/2]
	}
	return (values[n/2-1] + values[n/2]) / 2
}

// observations returns one metric in the original sample order.
func observations(samples []sample, key, metric string) []float64 {
	values := make([]float64, 0, len(samples))
	for _, sample := range samples {
		if row, ok := sample.rows[key]; ok {
			values = append(values, row[metric])
		}
	}
	return values
}

// regressions applies paired time budgets and median allocation budgets.
func regressions(runs results) ([]string, error) {
	base, current := runs.runs["base"], runs.runs["current"]
	n := len(base)
	if n < 10 || n != len(current) {
		return nil, fmt.Errorf("Need at least ten complete pairs")
	}
	var keys []string
	for _, key := range base[0].keys {
		if strings.HasSuffix(key, "/native") {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("No native measurements")
	}
	if _, ok := base[0].rows[consumer]; ok {
		keys = append(keys, consumer)
	}
	var failures []string
	for _, key := range keys {
		required := metrics[:3]
		if key == consumer {
			required = compileMetrics
		}
		for _, metric := range required {
			for _, samples := range [][]sample{base, current} {
				for _, sample := range samples {
					value, ok := sample.rows[key][metric]
					if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || (key == consumer && value == 0) {
						return nil, fmt.Errorf("Invalid %s in %s", metric, key)
					}
				}
			}
		}
		slow := 0
		for i := range base {
			if current[i].rows[key]["ns/op"] > 1.10*base[i].rows[key]["ns/op"] {
				slow++
			}
		}
		probability := 0.0
		// Log gamma keeps the exact sign-test formula usable beyond floating-point powers.
		for k := slow; k <= n; k++ {
			a, _ := math.Lgamma(float64(n + 1))
			b, _ := math.Lgamma(float64(k + 1))
			c, _ := math.Lgamma(float64(n - k + 1))
			probability += math.Exp(a - b - c - float64(n)*math.Ln2)
		}
		if probability <= 0.05/float64(len(keys)) {
			failures = append(failures, fmt.Sprintf("%s exceeded the time budget in %d/%d pairs", key, slow, n))
		}
		if strings.HasPrefix(key, "Parallel/") {
			continue
		}
		budgets := []struct {
			metric    string
			allowance float64
		}{{"allocs/op", 0}, {"B/op", 16}}
		if key == consumer {
			budgets = []struct {
				metric    string
				allowance float64
			}{{"archive-B", 0}}
		}
		for _, budget := range budgets {
			a := median(observations(base, key, budget.metric))
			b := median(observations(current, key, budget.metric))
			if b > a+math.Max(budget.allowance, a*0.02) {
				failures = append(failures, fmt.Sprintf("%s grew from %s to %s %s", key, strconv.FormatFloat(a, 'g', -1, 64), strconv.FormatFloat(b, 'g', -1, 64), budget.metric))
			}
		}
	}
	return failures, nil
}
