package models

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

var clients = []string{"raw", "orm", "gorm", "laravel", "bun", "ent"}
var operations = []string{"find", "list", "related", "nested", "count", "insert", "update", "mixed", "delete"}

const (
	rounds     = 24
	iterations = 1000
	schedule   = "network-write-turns-v2"
)

// run retains result order because workload direction is part of the schedule.
type run struct {
	Client      string            `json:"client"`
	Round       int               `json:"round"`
	Results     map[string]sample `json:"results"`
	resultOrder []string
}

// sample records a workload's measured cost and independently verified state.
type sample struct {
	NS       int64  `json:"ns"`
	Allocs   int64  `json:"allocs"`
	Bytes    int64  `json:"bytes"`
	Sum      int64  `json:"sum"`
	State    string `json:"state"`
	Engine   string `json:"engine,omitempty"`
	Position int    `json:"position"`
}

// expectedResults derives checksums and database states for a workload size.
func expectedResults(count int) map[string]sample {
	n := int64(count)
	sum := n * (n + 1) / 2
	updates := n / 5
	updatedIDs := 5 * updates * (updates + 1) / 2
	last := sum + 38*n + n/2
	const unchanged = "2000/2001000/0/0/0"
	var nested int64
	for i := int64(0); i < n; i++ {
		nested += i%100 + 23
	}
	return map[string]sample{
		"find":    {Sum: sum, State: unchanged},
		"list":    {Sum: last, State: unchanged},
		"related": {Sum: last + 2*n, State: unchanged},
		"nested":  {Sum: nested, State: unchanged},
		"count":   {Sum: 1000 * n, State: unchanged},
		"insert":  {Sum: 2000*n + sum, State: fmt.Sprintf("%d/%d/0/0/%d", 2000+n, 2001000+2000*n+sum, n)},
		"update":  {Sum: n, State: fmt.Sprintf("2000/2001000/%d/%d/0", n, sum)},
		"mixed":   {Sum: sum - updatedIDs + updates, State: fmt.Sprintf("2000/2001000/%d/%d/0", updates, updatedIDs)},
		"delete":  {Sum: n, State: fmt.Sprintf("%d/%d/0/0/0", 2000-n, 2001000-sum)},
	}
}

// clientOrder balances positions and directed neighbors over each six rounds.
func clientOrder(round int, op string) []string {
	workload := slices.Index(operations, op)
	if workload < 0 {
		panic("Unknown workload " + op)
	}
	order := make([]string, len(clients))
	for i, index := range []int{0, 1, 5, 2, 4, 3} {
		order[i] = clients[(index+round+workload)%len(clients)]
	}
	return order
}

// workloadOrder flips each cycle so every client position sees both directions.
func workloadOrder(round int) []string {
	order := slices.Clone(operations)
	if (round+round/len(clients))%2 != 0 {
		slices.Reverse(order)
	}
	return order
}

// verifyStatements ensures each client performs the same database operations.
func verifyStatements(database string, statements map[string]map[string][]string) error {
	for _, client := range clients {
		for _, op := range operations {
			queries := statements[client][op]
			readBack := client == "laravel" && op == "insert" && (database == "mysql" || database == "mariadb")
			count := 1
			switch op {
			case "related":
				count = 2
			case "nested":
				count = 3
			case "mixed":
				count = 5
			}
			if readBack {
				count = 2
			}
			if len(queries) != count {
				return fmt.Errorf("%s/%s statement count: got %d, want %d", client, op, len(queries), count)
			}
			for index, sql := range queries {
				verb := "SELECT"
				switch {
				case readBack && index == 1:
				case op == "mixed" && index == 4, op == "update":
					verb = "UPDATE"
				case op == "insert":
					verb = "INSERT"
				case op == "delete":
					verb = "DELETE"
				}
				if !regexp.MustCompile(`(?i)^` + verb + `\b`).MatchString(sql) {
					return fmt.Errorf("%s/%s SQL: expected %s at statement %d", client, op, verb, index)
				}
			}
		}
	}
	return nil
}

// verifyRun rejects incomplete samples, changed results, and scheduling drift.
func verifyRun(entry run, index, count int) error {
	if index < 0 || entry.Round != index/len(clients) || entry.Client != clients[index%len(clients)] {
		return fmt.Errorf("run %d client or round mismatch", index)
	}
	if len(entry.Results) != len(operations) {
		return fmt.Errorf("%s round %d workload count mismatch", entry.Client, entry.Round)
	}
	if entry.resultOrder != nil && !slices.Equal(entry.resultOrder, workloadOrder(entry.Round)) {
		return fmt.Errorf("%s round %d workload order mismatch", entry.Client, entry.Round)
	}
	checks := expectedResults(count)
	for _, op := range operations {
		result, ok := entry.Results[op]
		label := fmt.Sprintf("%s round %d %s", entry.Client, entry.Round, op)
		if !ok {
			return fmt.Errorf("%s missing workload", label)
		}
		if result.Position != slices.Index(clientOrder(entry.Round, op), entry.Client) {
			return fmt.Errorf("%s client order mismatch", label)
		}
		if err := verifySample(result, checks[op], label); err != nil {
			return err
		}
	}
	return nil
}

// UnmarshalJSON rejects absent fields that would otherwise look like zero values.
func (s *sample) UnmarshalJSON(data []byte) error {
	if _, _, err := decodeRequiredFields(data, "ns", "allocs", "bytes", "sum", "state", "position"); err != nil {
		return err
	}
	type plain sample
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*s = sample(decoded)
	return nil
}

// UnmarshalJSON retains workload key order for later schedule verification.
func (r *run) UnmarshalJSON(data []byte) error {
	fields, _, err := decodeRequiredFields(data, "client", "round", "results")
	if err != nil {
		return err
	}
	_, order, err := decodeRequiredFields(fields["results"])
	if err != nil {
		return err
	}
	type plain run
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = run(decoded)
	r.resultOrder = order
	return nil
}

// MarshalJSON writes workload keys in schedule order instead of map sort order.
func (r run) MarshalJSON() ([]byte, error) {
	order := workloadOrder(r.Round)
	if r.resultOrder != nil {
		order = r.resultOrder
	}
	if len(r.Results) != len(order) {
		return nil, fmt.Errorf("%s round %d workload count mismatch", r.Client, r.Round)
	}
	var results bytes.Buffer
	results.WriteByte('{')
	for i, op := range order {
		value, ok := r.Results[op]
		if !ok {
			return nil, fmt.Errorf("missing workload %s", op)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			results.WriteByte(',')
		}
		key, _ := json.Marshal(op)
		results.Write(key)
		results.WriteByte(':')
		results.Write(encoded)
	}
	results.WriteByte('}')
	return json.Marshal(struct {
		Client  string          `json:"client"`
		Round   int             `json:"round"`
		Results json.RawMessage `json:"results"`
	}{r.Client, r.Round, results.Bytes()})
}

// decodeRequiredFields preserves object order and rejects ambiguous duplicate keys.
func decodeRequiredFields(data []byte, required ...string) (map[string]json.RawMessage, []string, error) {
	if !json.Valid(data) {
		return nil, nil, fmt.Errorf("invalid JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, nil, fmt.Errorf("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	order := make([]string, 0)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, nil, err
		}
		key := token.(string)
		if _, exists := fields[key]; exists {
			return nil, nil, fmt.Errorf("duplicate field %s", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, nil, err
		}
		fields[key] = value
		order = append(order, key)
	}
	for _, key := range required {
		value, ok := fields[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, nil, fmt.Errorf("missing field %s", key)
		}
	}
	return fields, order, nil
}

// verifySample applies the same metric and state contract to ordinary and diagnostic samples.
func verifySample(result, expected sample, label string) error {
	const maxSafeInteger = 1<<53 - 1
	if result.NS <= 0 || result.NS > maxSafeInteger {
		return fmt.Errorf("%s invalid nanoseconds", label)
	}
	if result.Allocs <= 0 || result.Allocs > maxSafeInteger {
		return fmt.Errorf("%s invalid allocations", label)
	}
	if result.Bytes < result.Allocs || result.Bytes > maxSafeInteger {
		return fmt.Errorf("%s invalid allocated bytes", label)
	}
	if result.Sum != expected.Sum || result.State != expected.State {
		return fmt.Errorf("%s checksum or state mismatch", label)
	}
	return nil
}
