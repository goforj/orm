// Package models runs the published database workloads in a balanced order.
package models

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type report struct {
	Database     string                         `json:"database"`
	Driver       string                         `json:"driver,omitempty"`
	Date         string                         `json:"date"`
	CPU          string                         `json:"cpu"`
	Arch         string                         `json:"arch"`
	SQLite       string                         `json:"sqlite"`
	Versions     map[string]string              `json:"versions"`
	Fingerprint  string                         `json:"fingerprint"`
	Schedule     string                         `json:"schedule"`
	Iterations   int                            `json:"iterations"`
	Runs         []run                          `json:"runs"`
	Statements   map[string]map[string][]string `json:"statements"`
	Engine       string                         `json:"engine"`
	BooleanCount *booleanCount                  `json:"booleanCount,omitempty"`
}

// verify checks imported snapshots against the same contract as live runs.
func (r *report) verify(db, hash string, pins map[string]string) error {
	if r.Database != db || r.Fingerprint != hash || !maps.Equal(r.Versions, pins) {
		return fmt.Errorf("%s benchmark inputs differ from this checkout", db)
	}
	if r.Iterations != iterations || r.Schedule != schedule || len(r.Runs) != rounds*len(clients) {
		return fmt.Errorf("invalid %s schedule or run count", db)
	}
	if !engines[db].version.MatchString(r.Engine) {
		return fmt.Errorf("invalid %s engine version %q", db, r.Engine)
	}
	for _, v := range []string{r.Date, r.CPU, r.Arch, r.SQLite} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("missing %s environment metadata", db)
		}
	}
	if err := verifyStatements(db, r.Statements); err != nil {
		return err
	}
	for i, entry := range r.Runs {
		if err := verifyRun(entry, i, iterations); err != nil {
			return err
		}
	}
	return r.BooleanCount.verify(db, rounds, iterations)
}

// collect runs the same collection path for engines with a single driver.
func (r *report) collect(exec execute, smoke bool) error {
	return collectReports([]collection{{r, exec}}, smoke)
}

// collection keeps each driver's traces, measurements and diagnostics on the same connection settings.
type collection struct {
	data *report
	exec execute
}

// collectReports alternates the first SQLite driver each round while preserving each client's schedule.
func collectReports(all []collection, smoke bool) error {
	count, n := rounds, iterations
	if smoke {
		count, n = 1, 10
	}
	for _, c := range all {
		if err := c.data.prepare(c.exec, n); err != nil {
			return err
		}
	}
	for round := range count {
		for i := range all {
			c := all[driverIndex(round, i, len(all))]
			if err := c.data.collectRound(c.exec, round); err != nil {
				return fmt.Errorf("%s round %d: %w", c.data.label(), round+1, err)
			}
		}
	}
	if err := collectBooleanCounts(all, count); err != nil {
		return err
	}
	for _, c := range all {
		if smoke {
			fmt.Println(c.data.label(), "preflight passed")
		} else {
			fmt.Println(c.data.label(), "rounds complete")
		}
	}
	return nil
}

// driverIndex reverses the initial alternation after two six-round cycles.
// Each driver then goes first once for every client position and workload direction.
func driverIndex(round, position, drivers int) int {
	return (round + round/(2*len(clients)) + position) % drivers
}

// label distinguishes the two in-process runs in progress and failure messages.
func (r *report) label() string {
	if r.Driver != "" {
		return r.Driver
	}
	return r.Database
}

// prepare checks the selected driver and captures each client's SQL outside timed work.
func (r *report) prepare(exec execute, n int) error {
	info, err := exec("models", "version")
	if err != nil {
		return err
	}
	var version []string
	if err := json.Unmarshal([]byte(info), &version); err != nil || len(version) < 2 || !slices.Equal(version[2:], driverIdentity(r.Driver)) {
		return fmt.Errorf("%s: invalid client version response %q", r.label(), info)
	}
	r.SQLite, r.Arch = version[0], version[1]
	r.Date = time.Now().UTC().Format(time.DateOnly)
	r.Schedule, r.Iterations = schedule, n
	r.Statements = make(map[string]map[string][]string)
	for _, c := range clients {
		out, err := exec(append([]string{"models", "trace", c}, operations...)...)
		if err != nil {
			return err
		}
		var trace map[string][]string
		if err := json.Unmarshal([]byte(out), &trace); err != nil {
			return fmt.Errorf("%s trace: %w", c, err)
		}
		r.Statements[c] = trace
	}
	return verifyStatements(r.Database, r.Statements)
}

// driverIdentity leaves the version response for network databases unchanged.
func driverIdentity(driver string) []string {
	if driver == "" {
		return nil
	}
	return []string{driver}
}

// collectRound commits a round only after every client has verified its final state.
func (r *report) collectRound(exec execute, round int) error {
	entries := make(map[string]run)
	for _, c := range clients {
		entries[c] = run{Round: round, Client: c, Results: make(map[string]sample)}
	}
	for _, op := range workloadOrder(round) {
		if r.Iterations == iterations {
			fmt.Printf("%s round %d/%d  %s\n", r.label(), round+1, rounds, op)
		}
		order := clientOrder(round, op)
		args := workloadCommand(r.Database, op, r.Iterations, round)
		out, err := exec(append(args, order...)...)
		if err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		lines := strings.Split(out, "\n")
		if len(lines) != len(order) {
			return fmt.Errorf("%s returned %d samples", op, len(lines))
		}
		for pos, line := range lines {
			c, body, ok := strings.Cut(line, " ")
			if !ok || c != order[pos] {
				return fmt.Errorf("%s client out of order at position %d", op, pos)
			}
			// Position identifies the starting order, before any turn rotations.
			type measurement sample
			var result map[string]measurement
			if err := json.Unmarshal([]byte(body), &result); err != nil {
				return fmt.Errorf("%s/%s: %w", c, op, err)
			}
			m, ok := result[op]
			if !ok || len(result) != 1 {
				return fmt.Errorf("%s returned unexpected workload for %s", c, op)
			}
			if r.Engine == "" {
				r.Engine = m.Engine
			}
			if m.Engine != r.Engine || !engines[r.Database].version.MatchString(m.Engine) {
				return fmt.Errorf("%s/%s engine version mismatch: %q", c, op, m.Engine)
			}
			m.Engine, m.Position = "", pos
			entries[c].Results[op] = sample(m)
		}
	}
	for i, c := range clients {
		if err := verifyRun(entries[c], len(r.Runs)+i, r.Iterations); err != nil {
			return err
		}
	}
	for _, c := range clients {
		r.Runs = append(r.Runs, entries[c])
	}
	return nil
}

// workloadCommand interleaves durable writes so all clients see the same periods of disk activity.
func workloadCommand(database, op string, n, round int) []string {
	if database != "sqlite" {
		switch op {
		case "insert", "update", "delete", "mixed":
			return []string{"models", "turns", op, fmt.Sprint(n), turnOrder(round, op, n)}
		}
	}
	const script = `op=$1; n=$2; shift 2; for client do printf "%s " "$client"; models "$client" "$n" "$op"; done`
	return []string{"sh", "-ec", script, "measure", op, fmt.Sprint(n)}
}

// turnOrder encodes each five-operation turn as the slot of its warmed worker.
// Each row is a translation of the initial Williams order. A cyclic rotation
// instead would give some client pairs more than 50% more handoffs than others.
func turnOrder(round int, op string, n int) string {
	// Each row occurs five times. The 30 transitions contain each of the
	// five non-self predecessor differences six times, including wraparound.
	rows := [...]int{0, 0, 2, 1, 3, 3, 5, 4, 5, 3, 2, 1, 5, 3, 4, 4, 0, 0, 2, 3, 1, 1, 5, 4, 5, 4, 0, 1, 2, 2}
	// The final 20 cycles leave one fewer transition. Distribute that
	// remainder across the four blocks of six rounds.
	phase := [...]int{25, 27, 26, 20}[round/len(clients)]
	start := clientOrder(round, op)
	var order strings.Builder
	for cycle := 0; cycle*5 < n; cycle++ {
		shift := rows[(phase+cycle)%len(rows)] - rows[phase]
		for _, c := range clientOrder(round+len(clients)+shift, op) {
			order.WriteByte('0' + byte(slices.Index(start, c)))
		}
	}
	return order.String()
}
