package isolated

import (
	"encoding/csv"
	"fmt"
	"html"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// grouped adds thousands separators to the integral portion of formatted numbers.
func grouped(value string) string {
	end := strings.IndexAny(value, ".eE")
	if end < 0 {
		end = len(value)
	}
	start := 0
	if len(value) > 0 && (value[0] == '-' || value[0] == '+') {
		start = 1
	}
	for i := end - 3; i > start; i -= 3 {
		value = value[:i] + "," + value[i:]
	}
	return value
}

// number matches the significant-digit display used by the HTML report.
func number(value float64, precision int) string {
	return grouped(strconv.FormatFloat(value, 'g', precision, 64))
}

// csvNumber retains the legacy floating-point spelling in exported samples.
func csvNumber(value float64) string {
	if math.IsNaN(value) {
		return "nan"
	}
	if math.IsInf(value, 1) {
		return "inf"
	}
	if math.IsInf(value, -1) {
		return "-inf"
	}
	format := byte('f')
	if absolute := math.Abs(value); absolute != 0 && (absolute < 1e-4 || absolute >= 1e16) {
		format = 'g'
	}
	text := strconv.FormatFloat(value, format, -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}

// report writes each artifact from the same ordered observations.
func report(dest string, metadata []string, runs results) error {
	for _, label := range runs.labels {
		for _, sample := range runs.runs[label] {
			for _, key := range sample.keys {
				if strings.HasSuffix(key, "/native") {
					paired := strings.TrimSuffix(key, "/native") + "/gorm"
					if _, exists := sample.rows[paired]; !exists {
						return fmt.Errorf("missing paired GORM workload %s in %s", paired, label)
					}
				}
			}
		}
	}
	file, err := os.Create(filepath.Join(dest, "samples.csv"))
	if err != nil {
		return err
	}
	writer := csv.NewWriter(file)
	writer.UseCRLF = true
	columns := append(append([]string(nil), metrics...), "archive-B")
	header := append([]string{"version", "sample", "workload", "iterations"}, columns...)
	if err = writer.Write(header); err == nil {
		for _, label := range runs.labels {
			for i, sample := range runs.runs[label] {
				for _, key := range sample.keys {
					row := sample.rows[key]
					fields := []string{label, strconv.Itoa(i + 1), key, strconv.FormatFloat(row["iterations"], 'f', 0, 64)}
					for _, metric := range columns {
						value := ""
						if v, ok := row[metric]; ok {
							value = csvNumber(v)
						}
						fields = append(fields, value)
					}
					if err = writer.Write(fields); err != nil {
						break
					}
				}
				if err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
	}
	writer.Flush()
	if err == nil {
		err = writer.Error()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := snapshot(dest, metadata, runs); err != nil {
		return err
	}
	return render(dest, metadata, runs)
}

// snapshot preserves paired wins alongside medians for a compact review artifact.
func snapshot(dest string, metadata []string, runs results) error {
	lines := []string{"# Isolated client measurements", ""}
	for _, line := range metadata {
		lines = append(lines, "- "+line)
	}
	lines = append(lines, "", "Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.", "", "| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |", "|---|---:|---:|---:|---:|---:|---:|")
	current := runs.runs["current"]
	for _, key := range current[0].keys {
		if !strings.HasSuffix(key, "/native") {
			continue
		}
		caseName := key[:strings.LastIndex(key, "/")]
		gorm := caseName + "/gorm"
		wins := 0
		for _, sample := range current {
			if sample.rows[key]["ns/op"] < sample.rows[gorm]["ns/op"] {
				wins++
			}
		}
		var times []string
		for _, column := range []struct{ label, api string }{{"current", "sql"}, {"current", "gorm"}, {"current", "native"}, {"base", "native"}} {
			values := observations(runs.runs[column.label], caseName+"/"+column.api, "ns/op")
			value := "n/a"
			if len(values) > 0 {
				value = grouped(fmt.Sprintf("%.1f", median(values)))
			}
			times = append(times, value)
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %d/%d | %s / %s |", caseName, strings.Join(times, " | "), wins, len(current), strconv.FormatFloat(median(observations(current, gorm, "allocs/op")), 'g', -1, 64), strconv.FormatFloat(median(observations(current, key, "allocs/op")), 'g', -1, 64)))
	}
	return os.WriteFile(filepath.Join(dest, "summary.md"), []byte(strings.Join(lines, "\n")+"\n"), 0600)
}

var naturalParts = regexp.MustCompile(`\d+|\D+`)

// naturalLess orders workload sizes numerically while preserving textual groups.
func naturalLess(a, b string) bool {
	aa, bb := naturalParts.FindAllString(a, -1), naturalParts.FindAllString(b, -1)
	for i := 0; i < len(aa) && i < len(bb); i++ {
		if aa[i] == bb[i] {
			continue
		}
		if digits(aa[i]) && digits(bb[i]) {
			av := strings.TrimLeft(aa[i], "0")
			bv := strings.TrimLeft(bb[i], "0")
			if len(av) != len(bv) {
				return len(av) < len(bv)
			}
			if av == bv {
				continue
			}
			return av < bv
		}
		return aa[i] < bb[i]
	}
	return len(aa) < len(bb)
}

// escape matches the report's HTML escaping, including quote entities.
func escape(value string) string {
	value = html.EscapeString(value)
	value = strings.ReplaceAll(value, "&#39;", "&#x27;")
	return strings.ReplaceAll(value, "&#34;", "&quot;")
}

// render displays complete ranges and paired comparisons for each workload group.
func render(dest string, metadata []string, runs results) error {
	page := []string{`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>GoForj ORM benchmarks</title>
<style>
body{margin:3rem auto;padding:0 1rem;max-width:1150px;background:#101824;color:#eef5ff;font:16px/1.5 system-ui}
h1,h2{line-height:1.2}p,small{color:#b1c0d3}small{display:block;font-size:12px}
table{border-collapse:collapse;width:100%;font-variant-numeric:tabular-nums}
th,td{padding:10px;text-align:right;border-bottom:1px solid #324153;white-space:nowrap}
th:first-child{text-align:left}div{overflow:auto}summary,a,strong,.native{color:#75e4cb}
summary{cursor:pointer;padding:12px 0}h2{margin-top:2rem}code{overflow-wrap:anywhere}
</style>
<strong>GoForj ORM / isolated benchmarks</strong><h1>Client performance</h1>
<p>Median per operation with the full sample range below. Faster counts compare matching sample numbers. The fixture returns rows in memory.
Server time, network latency and durable writes are excluded. Negative time deltas favor current native.</p>`}
	for _, line := range metadata {
		page = append(page, "<small><code>"+escape(line)+"</code></small>")
	}
	page = append(page, `<p><a href="samples.csv">Download samples</a> · <a href="summary.md">Markdown summary</a></p>`)
	for _, group := range []struct{ name, title, description string }{{"Dispatch", "Single operations", "One lookup or one update through database/sql."}, {"Build", "Query construction", "Filters compile without execution. Relationships register a nested preload. Projections and joins dispatch to an empty result set."}, {"Read", "Hydration and graphs", "Flat scans vary the row count. Graph labels show levels × children per owner with eight roots."}, {"Parallel", "Concurrent requests", "Each operation is a lookup or one lookup plus one update. GC metrics cover the process during the timed interval."}} {
		page = append(page, "<h2>"+group.title+"</h2><p>"+group.description+"</p>")
		seen := map[string]bool{}
		var cases []string
		for _, key := range runs.runs["current"][0].keys {
			if strings.HasPrefix(key, group.name+"/") {
				name := key[:strings.LastIndex(key, "/")]
				if !seen[name] {
					seen[name] = true
					cases = append(cases, name)
				}
			}
		}
		sort.SliceStable(cases, func(i, j int) bool { return naturalLess(cases[i], cases[j]) })
		displayed := metrics[:3]
		if group.name == "Parallel" {
			displayed = metrics
		}
		for _, metric := range displayed {
			if metric != "ns/op" {
				page = append(page, "<details><summary>"+metric+"</summary>")
			}
			page = append(page, "<div><table><tr><th>"+metric+"</th>")
			columns := []struct{ label, api, name string }{{"current", "sql", "Raw SQL"}, {"current", "gorm", "GORM"}, {"current", "native", "Native"}}
			_, base := runs.runs["base"]
			if base {
				columns = append(columns, struct{ label, api, name string }{"base", "native", "Base native"})
			}
			for _, column := range columns {
				page = append(page, "<th>"+column.name+"</th>")
			}
			if metric == "ns/op" {
				page = append(page, "<th>vs GORM</th>")
				if base {
					page = append(page, "<th>vs base</th>")
				}
			}
			page = append(page, "</tr>")
			for _, caseName := range cases {
				page = append(page, "<tr><th>"+escape(strings.Split(caseName, "/")[1])+"</th>")
				medians := map[string]float64{}
				times := map[string][]float64{}
				for _, column := range columns {
					key := caseName + "/" + column.api
					if _, ok := runs.runs[column.label][0].rows[key]; !ok {
						page = append(page, "<td>n/a</td>")
						continue
					}
					values := observations(runs.runs[column.label], key, metric)
					times[column.name] = values
					m := median(values)
					medians[column.name] = m
					low, high := values[0], values[0]
					for _, value := range values {
						low = math.Min(low, value)
						high = math.Max(high, value)
					}
					style := ""
					if column.name == "Native" {
						style = ` class="native"`
					}
					page = append(page, fmt.Sprintf("<td%s>%s<small>%s to %s</small></td>", style, number(m, 5), number(low, 4), number(high, 4)))
				}
				if metric == "ns/op" {
					for _, other := range []string{"GORM", "Base native"} {
						if otherMedian, ok := medians[other]; ok {
							delta := medians["Native"]/otherMedian - 1
							wins := 0
							for i, value := range times["Native"] {
								if i < len(times[other]) && value < times[other][i] {
									wins++
								}
							}
							page = append(page, fmt.Sprintf("<td>%+.1f%%<small>Faster in %d/%d</small></td>", delta*100, wins, len(times[other])))
						}
					}
				}
				page = append(page, "</tr>")
			}
			page = append(page, "</table></div>")
			if metric != "ns/op" {
				page = append(page, "</details>")
			}
		}
	}
	return os.WriteFile(filepath.Join(dest, "index.html"), []byte(strings.Join(page, "\n")), 0600)
}
