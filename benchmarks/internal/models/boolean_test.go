package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// validBooleanCount supplies complete diagnostics for smoke and offline checks.
func validBooleanCount(database string, count, n int) *booleanCount {
	bound, fixed := "?", "1"
	if database == "postgres" {
		bound, fixed = "$1", "TRUE"
	}
	b := &booleanCount{Statements: make(map[string]string)}
	for _, client := range booleanClients {
		value := bound
		if strings.HasSuffix(client, "-fixed") {
			value = fixed
		}
		b.Statements[client] = "SELECT COUNT(*) FROM posts WHERE published = " + value
		if strings.HasPrefix(client, "orm") {
			b.Statements[client] = `SELECT COUNT(*) FROM "posts" WHERE "published" = ` + value
			if database == "mysql" || database == "mariadb" {
				b.Statements[client] = strings.ReplaceAll(b.Statements[client], `"`, "`")
			}
		}
	}
	for round := range count {
		var entries []booleanSample
		for pos, client := range booleanOrder(round) {
			m := expectedResults(n)["count"]
			m.NS, m.Allocs, m.Bytes, m.Position = 1, 2, 8, pos
			entries = append(entries, booleanSample{Client: client, sample: m})
		}
		b.Rounds = append(b.Rounds, entries)
	}
	return b
}

// TestBooleanSchedule verifies six complete Williams blocks without changing main clients.
func TestBooleanSchedule(t *testing.T) {
	for start := 0; start < rounds; start += 4 {
		positions, neighbors := make(map[string]int), make(map[string]int)
		for round := start; round < start+4; round++ {
			order := booleanOrder(round)
			for pos, client := range order {
				positions[fmt.Sprint(pos)+client]++
				if pos > 0 {
					neighbors[order[pos-1]+"/"+client]++
				}
			}
		}
		if len(positions) != 16 || len(neighbors) != 12 {
			t.Fatal(positions, neighbors)
		}
		for _, counts := range []map[string]int{positions, neighbors} {
			for _, count := range counts {
				if count != 1 {
					t.Fatal(counts)
				}
			}
		}
	}
}

// TestBooleanValidation rejects changes to the diagnostic contract and every metric.
func TestBooleanValidation(t *testing.T) {
	for database := range engines {
		if err := validBooleanCount(database, rounds, iterations).verify(database, rounds, iterations); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(*booleanCount){
		"rounds":          func(b *booleanCount) { b.Rounds = nil },
		"arms":            func(b *booleanCount) { b.Rounds[0] = b.Rounds[0][:3] },
		"client":          func(b *booleanCount) { b.Rounds[0][0].Client = "raw" },
		"position":        func(b *booleanCount) { b.Rounds[0][0].Position++ },
		"engine":          func(b *booleanCount) { b.Rounds[0][0].Engine = "16.16" },
		"ns":              func(b *booleanCount) { b.Rounds[0][0].NS = 0 },
		"ns range":        func(b *booleanCount) { b.Rounds[0][0].NS = 1 << 53 },
		"allocs":          func(b *booleanCount) { b.Rounds[0][0].Allocs = 0 },
		"allocs range":    func(b *booleanCount) { b.Rounds[0][0].Allocs = 1 << 53 },
		"bytes":           func(b *booleanCount) { b.Rounds[0][0].Bytes = 0 },
		"bytes range":     func(b *booleanCount) { b.Rounds[0][0].Bytes = 1 << 53 },
		"sum":             func(b *booleanCount) { b.Rounds[0][0].Sum++ },
		"state":           func(b *booleanCount) { b.Rounds[0][0].State = "wrong" },
		"missing SQL":     func(b *booleanCount) { delete(b.Statements, "orm") },
		"extra SQL":       func(b *booleanCount) { b.Statements["other"] = "SELECT 1" },
		"bound SQL":       func(b *booleanCount) { b.Statements["orm"] = b.Statements["orm-fixed"] },
		"fixed SQL":       func(b *booleanCount) { b.Statements["raw-fixed"] = b.Statements["raw"] },
		"wrong predicate": func(b *booleanCount) { b.Statements["orm"] += " OR TRUE" },
		"quoted literal": func(b *booleanCount) {
			b.Statements["orm-fixed"] = `SELECT COUNT(*) FROM "posts" WHERE "published" = "TRUE"`
		},
		"quoted parameter": func(b *booleanCount) { b.Statements["raw"] = `SELECT COUNT(*) FROM posts WHERE published = "$1"` },
	} {
		t.Run(name, func(t *testing.T) {
			b := validBooleanCount("postgres", rounds, iterations)
			mutate(b)
			if err := b.verify("postgres", rounds, iterations); err == nil {
				t.Fatal("accepted invalid diagnostic")
			}
		})
	}
	var missing *booleanCount
	if err := missing.verify("postgres", rounds, iterations); err == nil {
		t.Fatal("accepted missing diagnostic")
	}
}

// TestBooleanJSON requires explicit zero-valued fields and retains arm identity.
func TestBooleanJSON(t *testing.T) {
	b := validBooleanCount("sqlite", 1, 10)
	encoded, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var decoded booleanCount
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := decoded.verify("sqlite", 1, 10); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"client", "ns", "allocs", "bytes", "sum", "state", "position"} {
		for _, null := range []bool{false, true} {
			data, _ := json.Marshal(b.Rounds[0][0])
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			delete(fields, field)
			if null {
				fields[field] = json.RawMessage("null")
			}
			data, _ = json.Marshal(fields)
			var entry booleanSample
			if err := json.Unmarshal(data, &entry); err == nil {
				t.Fatal("accepted missing", field)
			}
		}
	}
}

// TestBooleanCollection covers smoke, full rounds, and failures before committing diagnostics.
func TestBooleanCollection(t *testing.T) {
	for _, fault := range []string{"", "full", "exec", "trace json", "trace count", "trace SQL", "short", "order", "json", "workload", "version", "checksum", "state"} {
		t.Run(fault, func(t *testing.T) {
			n, count := 10, 1
			if fault == "full" {
				n, count, fault = iterations, rounds, ""
			}
			r := report{Database: "postgres", Iterations: n, Engine: "16.16"}
			calls := 0
			exec := func(args ...string) (string, error) {
				if fault == "exec" {
					return "", errors.New("failed")
				}
				if args[0] == "models" {
					if fault == "trace json" {
						return "{", nil
					}
					queries := []string{validBooleanCount("postgres", 1, 10).Statements[args[2]]}
					if fault == "trace count" {
						queries = nil
					}
					if fault == "trace SQL" {
						queries = []string{"SELECT 1"}
					}
					data, _ := json.Marshal(map[string][]string{"count": queries})
					return string(data), nil
				}
				if !slices.Equal(args[4:6], []string{"count", fmt.Sprint(n)}) {
					t.Fatal(args)
				}
				order := booleanOrder(calls)
				calls++
				if !slices.Equal(args[6:], order) {
					t.Fatal(args)
				}
				var lines []string
				for pos, client := range order {
					m := expectedResults(n)["count"]
					m.NS, m.Allocs, m.Bytes, m.Engine = 1, 2, 8, "16.16"
					op := "count"
					if pos == 0 {
						switch fault {
						case "short":
							continue
						case "order":
							client = "wrong"
						case "json":
							lines = append(lines, client+" {")
							continue
						case "workload":
							op = "find"
						case "version":
							m.Engine = "16.15"
						case "checksum":
							m.Sum++
						case "state":
							m.State = "wrong"
						}
					}
					data, _ := json.Marshal(map[string]sample{op: m})
					lines = append(lines, client+" "+string(data))
				}
				return strings.Join(lines, "\n"), nil
			}
			err := collectBooleanCounts([]collection{{&r, exec}}, count)
			if fault == "" {
				if err != nil || r.BooleanCount == nil || calls != count {
					t.Fatal(err, calls)
				}
			} else if err == nil || r.BooleanCount != nil {
				t.Fatal("accepted", fault, err)
			}
		})
	}
}

// TestBooleanSmokeHandoff requires ordinary workloads to finish before the diagnostic starts.
func TestBooleanSmokeHandoff(t *testing.T) {
	r := report{Database: "postgres"}
	workloads, diagnostic := 0, 0
	exec := func(args ...string) (string, error) {
		if args[0] == "models" && args[1] == "version" {
			return `["3.50","arm64"]`, nil
		}
		if args[0] == "models" && args[1] == "trace" {
			var trace map[string][]string
			if len(args) == 4 {
				if workloads != len(operations) {
					t.Fatal("diagnostic trace before ordinary rounds", workloads)
				}
				trace = map[string][]string{"count": {validBooleanCount("postgres", 1, 10).Statements[args[2]]}}
			} else {
				trace = validStatements("postgres")[args[2]]
			}
			data, _ := json.Marshal(trace)
			return string(data), nil
		}
		op, order := args[2], args[5:]
		if args[0] == "sh" {
			op, order = args[4], args[6:]
		}
		if len(order) == len(booleanClients) {
			if workloads != len(operations) {
				t.Fatal("diagnostic before ordinary rounds", workloads)
			}
			diagnostic++
		} else {
			workloads++
		}
		var lines []string
		for _, client := range order {
			m := expectedResults(10)[op]
			m.NS, m.Allocs, m.Bytes, m.Engine = 1, 2, 8, "16.16"
			data, _ := json.Marshal(map[string]sample{op: m})
			lines = append(lines, client+" "+string(data))
		}
		return strings.Join(lines, "\n"), nil
	}
	if err := r.collect(exec, true); err != nil {
		t.Fatal(err)
	}
	if r.Iterations != 10 || len(r.Runs) != len(clients) || diagnostic != 1 || len(r.BooleanCount.Rounds) != 1 {
		t.Fatal("incomplete smoke handoff", r, diagnostic)
	}
}
