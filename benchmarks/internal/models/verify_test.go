package models

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestExpectedResults checks one cycle, the smoke test, and the full comparison.
func TestExpectedResults(t *testing.T) {
	const unchanged = "2000/2001000/0/0/0"
	for _, test := range []struct {
		count int
		want  map[string]sample
	}{
		{5, map[string]sample{
			"find": {Sum: 15, State: unchanged}, "list": {Sum: 207, State: unchanged},
			"related": {Sum: 217, State: unchanged}, "nested": {Sum: 125, State: unchanged},
			"count":  {Sum: 5000, State: unchanged},
			"insert": {Sum: 10015, State: "2005/2011015/0/0/5"},
			"update": {Sum: 5, State: "2000/2001000/5/15/0"},
			"mixed":  {Sum: 11, State: "2000/2001000/1/5/0"},
			"delete": {Sum: 5, State: "1995/2000985/0/0/0"},
		}},
		{10, map[string]sample{
			"find": {Sum: 55, State: unchanged}, "list": {Sum: 440, State: unchanged},
			"related": {Sum: 460, State: unchanged}, "nested": {Sum: 275, State: unchanged},
			"count":  {Sum: 10000, State: unchanged},
			"insert": {Sum: 20055, State: "2010/2021055/0/0/10"},
			"update": {Sum: 10, State: "2000/2001000/10/55/0"},
			"mixed":  {Sum: 42, State: "2000/2001000/2/15/0"},
			"delete": {Sum: 10, State: "1990/2000945/0/0/0"},
		}},
		{1000, map[string]sample{
			"find": {Sum: 500500, State: unchanged}, "list": {Sum: 539000, State: unchanged},
			"related": {Sum: 541000, State: unchanged}, "nested": {Sum: 72500, State: unchanged},
			"count":  {Sum: 1000000, State: unchanged},
			"insert": {Sum: 2500500, State: "3000/4501500/0/0/1000"},
			"update": {Sum: 1000, State: "2000/2001000/1000/500500/0"},
			"mixed":  {Sum: 400200, State: "2000/2001000/200/100500/0"},
			"delete": {Sum: 1000, State: "1000/1500500/0/0/0"},
		}},
	} {
		t.Run(fmt.Sprint(test.count), func(t *testing.T) {
			got := expectedResults(test.count)
			for _, op := range operations {
				if got[op] != test.want[op] {
					t.Errorf("%s = %+v, want %+v", op, got[op], test.want[op])
				}
			}
		})
	}
}

// TestTurnOrder checks every handoff, including the transition between two cycles.
func TestTurnOrder(t *testing.T) {
	for _, op := range []string{"insert", "update", "delete", "mixed"} {
		positions := make(map[[2]int]int)
		neighbors := make(map[[2]int]int)
		for round := range rounds {
			start := clientOrder(round, op)
			slots := turnOrder(round, op, iterations)
			if len(slots) != 1200 || slots[:6] != "012345" {
				t.Fatal(op, round, slots)
			}
			var local [6][6]int
			prev := -1
			for i := range slots {
				curr := slices.Index(clients, start[slots[i]-'0'])
				pos := i % len(clients)
				local[curr][pos]++
				positions[[2]int{curr, pos}]++
				if prev >= 0 {
					neighbors[[2]int{prev, curr}]++
				}
				prev = curr
			}
			for _, row := range local {
				for _, count := range row {
					if count != 33 && count != 34 {
						t.Fatal(op, round, row)
					}
				}
			}
		}
		for i := range clients {
			for j := range clients {
				if positions[[2]int{i, j}] != 800 {
					t.Fatal(op, positions)
				}
				n := neighbors[[2]int{i, j}]
				if i == j && n != 0 || i != j && n != 959 && n != 960 {
					t.Fatal(op, neighbors)
				}
			}
		}
	}
}

// TestScheduleBalance checks positions, directed neighbors, and both directions.
func TestScheduleBalance(t *testing.T) {
	if got := clientOrder(0, "find"); !slices.Equal(got, []string{"raw", "orm", "ent", "gorm", "bun", "laravel"}) {
		t.Fatalf("first order = %v", got)
	}
	for _, op := range operations {
		for start := 0; start < rounds; start += len(clients) {
			neighbors := make(map[string]bool)
			positions := make([]map[string]bool, len(clients))
			for i := range positions {
				positions[i] = make(map[string]bool)
			}
			for round := start; round < start+len(clients); round++ {
				for position, client := range clientOrder(round, op) {
					positions[position][client] = true
					if position > 0 {
						neighbors[clientOrder(round, op)[position-1]+"/"+client] = true
					}
				}
			}
			if len(neighbors) != 30 {
				t.Errorf("%s cycle %d has %d directed neighbors", op, start, len(neighbors))
			}
			for position, seen := range positions {
				if len(seen) != len(clients) {
					t.Errorf("%s cycle %d position %d sees %v", op, start, position, seen)
				}
			}
		}
		for _, client := range clients {
			for position := range clients {
				forward, reverse := 0, 0
				for round := 0; round < rounds; round++ {
					if clientOrder(round, op)[position] == client {
						if workloadOrder(round)[0] == "find" {
							forward++
						} else {
							reverse++
						}
					}
				}
				if forward != 2 || reverse != 2 {
					t.Errorf("%s %s position %d direction counts = %d/%d", op, client, position, forward, reverse)
				}
			}
		}
	}
	for round, reverse := range []bool{false, true, false, true, false, true, true, false} {
		want := slices.Clone(operations)
		if reverse {
			slices.Reverse(want)
		}
		if !slices.Equal(workloadOrder(round), want) {
			t.Errorf("round %d workload order = %v, want %v", round, workloadOrder(round), want)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("unknown workload did not panic")
		}
	}()
	clientOrder(0, "unknown")
}

// validStatements models the required SQL sequence for each client.
func validStatements(database string) map[string]map[string][]string {
	statements := make(map[string]map[string][]string)
	for _, client := range clients {
		statements[client] = map[string][]string{
			"find": {"SELECT id"}, "list": {"SELECT *"}, "count": {"SELECT count(*)"},
			"related": {"SELECT posts", "SELECT comments"},
			"nested":  {"SELECT blogs", "SELECT posts", "SELECT comments"},
			"insert":  {"INSERT INTO posts"}, "update": {"UPDATE posts"}, "delete": {"DELETE FROM posts"},
			"mixed": {"SELECT 1", "SELECT 2", "SELECT 3", "SELECT 4", "UPDATE posts"},
		}
	}
	if database == "mysql" || database == "mariadb" {
		statements["laravel"]["insert"] = append(statements["laravel"]["insert"], "select posts")
	}
	return statements
}

// TestVerifyStatements covers read-back exceptions and query count and verb drift.
func TestVerifyStatements(t *testing.T) {
	for _, database := range []string{"sqlite", "postgres", "mysql", "mariadb"} {
		t.Run(database, func(t *testing.T) {
			if err := verifyStatements(database, validStatements(database)); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, test := range []struct {
		name   string
		mutate func(map[string]map[string][]string)
		label  string
	}{
		{"extra query", func(s map[string]map[string][]string) { s["raw"]["find"] = append(s["raw"]["find"], "SELECT 2") }, "raw/find"},
		{"missing child", func(s map[string]map[string][]string) { s["ent"]["nested"] = s["ent"]["nested"][:2] }, "ent/nested"},
		{"wrong mixed write", func(s map[string]map[string][]string) { s["bun"]["mixed"][4] = "SELECT 5" }, "bun/mixed"},
		{"wrong read back", func(s map[string]map[string][]string) { s["laravel"]["insert"][1] = "INSERT posts" }, "laravel/insert"},
		{"missing read back", func(s map[string]map[string][]string) { s["laravel"]["insert"] = s["laravel"]["insert"][:1] }, "laravel/insert"},
		{"missing client", func(s map[string]map[string][]string) { delete(s, "orm") }, "orm/find"},
		{"missing operation", func(s map[string]map[string][]string) { delete(s["gorm"], "related") }, "gorm/related"},
		{"verb boundary", func(s map[string]map[string][]string) { s["raw"]["find"][0] = "SELECTED posts" }, "raw/find"},
		{"leading space", func(s map[string]map[string][]string) { s["raw"]["find"][0] = " SELECT posts" }, "raw/find"},
	} {
		t.Run(test.name, func(t *testing.T) {
			statements := validStatements("mysql")
			test.mutate(statements)
			if err := verifyStatements("mysql", statements); err == nil || !strings.Contains(err.Error(), test.label) {
				t.Fatalf("got %v, want error containing %q", err, test.label)
			}
		})
	}
	if err := verifyStatements("postgres", validStatements("mysql")); err == nil {
		t.Fatal("unexpected insert read-back accepted")
	}
}

// validRun supplies a complete sample set without relying on JSON defaults.
func validRun(index, count int) run {
	entry := run{Client: clients[index%len(clients)], Round: index / len(clients), Results: expectedResults(count)}
	for _, op := range operations {
		result := entry.Results[op]
		result.NS, result.Allocs, result.Bytes = 1, 2, 8
		result.Position = slices.Index(clientOrder(entry.Round, op), entry.Client)
		entry.Results[op] = result
	}
	return entry
}

// TestVerifyRun rejects changed metadata, incomplete workloads, and invalid metrics.
func TestVerifyRun(t *testing.T) {
	for index := 0; index < rounds*len(clients); index++ {
		if err := verifyRun(validRun(index, iterations), index, iterations); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		name   string
		mutate func(*run)
	}{
		{"round", func(r *run) { r.Round++ }},
		{"client", func(r *run) { r.Client = "orm" }},
		{"missing workload", func(r *run) { delete(r.Results, "find") }},
		{"unknown workload", func(r *run) { r.Results["unknown"] = r.Results["find"]; delete(r.Results, "find") }},
		{"workload order", func(r *run) { r.resultOrder = workloadOrder(1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := validRun(0, 5)
			test.mutate(&entry)
			if err := verifyRun(entry, 0, 5); err == nil {
				t.Fatal("invalid run accepted")
			}
		})
	}
	for _, test := range []struct {
		name   string
		mutate func(*sample)
	}{
		{"position", func(s *sample) { s.Position++ }},
		{"zero nanoseconds", func(s *sample) { s.NS = 0 }},
		{"negative nanoseconds", func(s *sample) { s.NS = -1 }},
		{"unsafe nanoseconds", func(s *sample) { s.NS = 1 << 53 }},
		{"zero allocations", func(s *sample) { s.Allocs = 0 }},
		{"unsafe allocations", func(s *sample) { s.Allocs = 1 << 53 }},
		{"small bytes", func(s *sample) { s.Bytes = s.Allocs - 1 }},
		{"unsafe bytes", func(s *sample) { s.Bytes = 1 << 53 }},
		{"sum", func(s *sample) { s.Sum++ }},
		{"state", func(s *sample) { s.State = "wrong" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := validRun(0, 5)
			result := entry.Results["find"]
			test.mutate(&result)
			entry.Results["find"] = result
			if err := verifyRun(entry, 0, 5); err == nil {
				t.Fatal("invalid sample accepted")
			}
		})
	}
	if err := verifyRun(validRun(0, 5), -1, 5); err == nil {
		t.Fatal("negative index accepted")
	}
}

// TestRunJSONOrder verifies serialization parity and rejects reordered input.
func TestRunJSONOrder(t *testing.T) {
	for index := 0; index < rounds*len(clients); index++ {
		original := validRun(index, 5)
		encoded, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		var decoded run
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(decoded.resultOrder, workloadOrder(original.Round)) {
			t.Fatalf("round %d JSON order = %v", original.Round, decoded.resultOrder)
		}
		if err := verifyRun(decoded, index, 5); err != nil {
			t.Fatal(err)
		}
	}
	entry := validRun(0, 5)
	entry.resultOrder = workloadOrder(1)
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var decoded run
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if err := verifyRun(decoded, 0, 5); err == nil || !strings.Contains(err.Error(), "workload order") {
		t.Fatalf("reordered JSON got %v", err)
	}
	for _, mutate := range []func(*run){
		func(r *run) { delete(r.Results, "find") },
		func(r *run) { r.Results["unknown"] = r.Results["find"]; delete(r.Results, "find") },
	} {
		entry := validRun(0, 5)
		mutate(&entry)
		if _, err := json.Marshal(entry); err == nil {
			t.Fatal("incomplete run serialized")
		}
	}
}

// TestJSONRequiredFields ensures missing and null fields cannot become valid zeros.
func TestJSONRequiredFields(t *testing.T) {
	encoded, err := json.Marshal(validRun(0, 5))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"client", "round", "results"} {
		for _, null := range []bool{false, true} {
			t.Run(fmt.Sprintf("run/%s/null=%v", field, null), func(t *testing.T) {
				copy := make(map[string]json.RawMessage)
				for key, value := range fields {
					copy[key] = value
				}
				delete(copy, field)
				if null {
					copy[field] = json.RawMessage("null")
				}
				bad, _ := json.Marshal(copy)
				var decoded run
				if err := json.Unmarshal(bad, &decoded); err == nil {
					t.Fatal("missing field accepted")
				}
			})
		}
	}
	metric, err := json.Marshal(validRun(0, 5).Results["find"])
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]json.RawMessage
	if err := json.Unmarshal(metric, &metrics); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"ns", "allocs", "bytes", "sum", "state", "position"} {
		for _, null := range []bool{false, true} {
			t.Run(fmt.Sprintf("sample/%s/null=%v", field, null), func(t *testing.T) {
				copy := make(map[string]json.RawMessage)
				for key, value := range metrics {
					copy[key] = value
				}
				delete(copy, field)
				if null {
					copy[field] = json.RawMessage("null")
				}
				bad, _ := json.Marshal(copy)
				var decoded sample
				if err := json.Unmarshal(bad, &decoded); err == nil {
					t.Fatal("missing metric accepted")
				}
			})
		}
	}
	for _, bad := range []string{
		`null`, `[]`, `{`, `{} {}`, `{"client":"raw","client":"orm","round":0,"results":{}}`,
		`{"client":1,"round":0,"results":{}}`, `{"client":"raw","round":0,"results":[]}`,
		`{"client":"raw","round":0,"results":{"find":{},"find":{}}}`,
	} {
		var decoded run
		if err := json.Unmarshal([]byte(bad), &decoded); err == nil {
			t.Errorf("invalid run accepted: %s", bad)
		}
	}
	for _, bad := range []string{
		`null`, `[]`, `{}`, `{"ns":1,"ns":2,"allocs":2,"bytes":8,"sum":15,"state":"ok","position":0}`,
		`{"ns":1.5,"allocs":2,"bytes":8,"sum":15,"state":"ok","position":0}`,
		`{"ns":1,"allocs":2,"bytes":8,"sum":15,"state":"ok","position":"0"}`,
	} {
		var decoded sample
		if err := json.Unmarshal([]byte(bad), &decoded); err == nil {
			t.Errorf("invalid sample accepted: %s", bad)
		}
	}
}
