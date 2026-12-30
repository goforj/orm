package models

import (
	"encoding/json"
	"fmt"
	"strings"
)

var booleanClients = []string{"orm", "orm-fixed", "raw", "raw-fixed"}

// booleanCount retains the separate diagnostic without changing the main comparison.
type booleanCount struct {
	Statements map[string]string `json:"statements"`
	Rounds     [][]booleanSample `json:"rounds"`
}

// booleanSample identifies an arm and reuses the ordinary measurement fields.
type booleanSample struct {
	Client string `json:"client"`
	sample
}

// UnmarshalJSON requires the arm identity as well as every ordinary sample field.
func (b *booleanSample) UnmarshalJSON(data []byte) error {
	fields, _, err := decodeRequiredFields(data, "client")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(fields["client"], &b.Client); err != nil {
		return err
	}
	return json.Unmarshal(data, &b.sample)
}

// booleanOrder balances each position and directed neighbor every four rounds.
func booleanOrder(round int) []string {
	order := make([]string, len(booleanClients))
	for i, index := range []int{0, 1, 3, 2} {
		order[i] = booleanClients[(index+round)%len(booleanClients)]
	}
	return order
}

// verifyStatements checks the traced predicate, including the engine's literal spelling.
func (b *booleanCount) verifyStatements(database string) error {
	if len(b.Statements) != len(booleanClients) {
		return fmt.Errorf("%s boolean count statement count mismatch", database)
	}
	bound, fixed := "?", "1"
	if database == "postgres" {
		bound, fixed = "$1", "TRUE"
	}
	ormPrefix := `SELECT COUNT(*) FROM "posts" WHERE "published" = `
	if database == "mysql" || database == "mariadb" {
		ormPrefix = "SELECT COUNT(*) FROM `posts` WHERE `published` = "
	}
	for _, client := range booleanClients {
		value := bound
		if strings.HasSuffix(client, "-fixed") {
			value = fixed
		}
		prefix := "SELECT COUNT(*) FROM posts WHERE published = "
		if strings.HasPrefix(client, "orm") {
			prefix = ormPrefix
		}
		if b.Statements[client] != prefix+value {
			return fmt.Errorf("%s boolean count %s invalid SQL %q", database, client, b.Statements[client])
		}
	}
	return nil
}

// verify rejects missing diagnostics, invalid samples, and schedule drift on import.
func (b *booleanCount) verify(database string, count, n int) error {
	if b == nil || len(b.Rounds) != count {
		return fmt.Errorf("%s boolean count missing or invalid round count", database)
	}
	if err := b.verifyStatements(database); err != nil {
		return err
	}
	for round, entries := range b.Rounds {
		if err := verifyBooleanRound(entries, round, n); err != nil {
			return err
		}
	}
	return nil
}

// verifyBooleanRound checks the complete arm order before accepting any measurements.
func verifyBooleanRound(entries []booleanSample, round, n int) error {
	if len(entries) != len(booleanClients) {
		return fmt.Errorf("boolean count round %d arm count mismatch", round)
	}
	want := expectedResults(n)["count"]
	for pos, client := range booleanOrder(round) {
		entry := entries[pos]
		label := fmt.Sprintf("boolean count %s round %d", client, round)
		if entry.Client != client || entry.Position != pos || entry.Engine != "" {
			return fmt.Errorf("%s client, position or engine mismatch", label)
		}
		if err := verifySample(entry.sample, want, label); err != nil {
			return err
		}
	}
	return nil
}

// collectBooleanCounts keeps the diagnostic separate while retaining the main driver order.
func collectBooleanCounts(all []collection, count int) error {
	reports := make([]booleanCount, len(all))
	for i, c := range all {
		if err := reports[i].trace(c.exec, c.data.Database); err != nil {
			return fmt.Errorf("%s: %w", c.data.label(), err)
		}
	}
	for round := range count {
		for pos := range all {
			i := driverIndex(round, pos, len(all))
			c := all[i]
			if err := reports[i].collectRound(c, round); err != nil {
				return fmt.Errorf("%s: %w", c.data.label(), err)
			}
		}
	}
	for i, c := range all {
		if err := reports[i].verify(c.data.Database, count, c.data.Iterations); err != nil {
			return err
		}
		c.data.BooleanCount = &reports[i]
	}
	return nil
}

// trace checks the four predicate variants before measuring their costs.
func (b *booleanCount) trace(exec execute, database string) error {
	b.Statements = make(map[string]string)
	for _, client := range booleanClients {
		out, err := exec("models", "trace", client, "count")
		if err != nil {
			return err
		}
		var trace map[string][]string
		if err := json.Unmarshal([]byte(out), &trace); err != nil {
			return fmt.Errorf("boolean count %s trace: %w", client, err)
		}
		if len(trace) != 1 || len(trace["count"]) != 1 {
			return fmt.Errorf("boolean count %s unexpected trace", client)
		}
		b.Statements[client] = trace["count"][0]
	}
	return b.verifyStatements(database)
}

// collectRound verifies one diagnostic round before appending it to the report.
func (b *booleanCount) collectRound(c collection, round int) error {
	r := c.data
	order := booleanOrder(round)
	out, err := c.exec(append(workloadCommand(r.Database, "count", r.Iterations, round), order...)...)
	if err != nil {
		return err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != len(order) {
		return fmt.Errorf("boolean count round %d sample count mismatch", round)
	}
	entries := make([]booleanSample, len(order))
	for pos, line := range lines {
		client, body, ok := strings.Cut(line, " ")
		if !ok || client != order[pos] {
			return fmt.Errorf("boolean count round %d client out of order", round)
		}
		type measurement sample
		var result map[string]measurement
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			return fmt.Errorf("boolean count %s: %w", client, err)
		}
		m, ok := result["count"]
		if !ok || len(result) != 1 {
			return fmt.Errorf("boolean count %s unexpected workload", client)
		}
		if m.Engine != r.Engine || !engines[r.Database].version.MatchString(m.Engine) {
			return fmt.Errorf("boolean count %s engine version mismatch: %q", client, m.Engine)
		}
		m.Engine, m.Position = "", pos
		entries[pos] = booleanSample{Client: client, sample: sample(m)}
	}
	if err := verifyBooleanRound(entries, round, r.Iterations); err != nil {
		return err
	}
	b.Rounds = append(b.Rounds, entries)
	return nil
}
