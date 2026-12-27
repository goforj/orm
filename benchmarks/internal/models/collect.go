// Package models runs the published database workloads in a balanced order.
package models

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"
)

type report struct {
	Database    string                         `json:"database"`
	Date        string                         `json:"date"`
	CPU         string                         `json:"cpu"`
	Arch        string                         `json:"arch"`
	SQLite      string                         `json:"sqlite"`
	Versions    map[string]string              `json:"versions"`
	Fingerprint string                         `json:"fingerprint"`
	Schedule    string                         `json:"schedule"`
	Iterations  int                            `json:"iterations"`
	Runs        []run                          `json:"runs"`
	Statements  map[string]map[string][]string `json:"statements"`
	Engine      string                         `json:"engine"`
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
	return nil
}

// collect captures SQL once per client before rotating measured workloads.
func (r *report) collect(exec execute, smoke bool) error {
	info, err := exec("models", "version")
	if err != nil {
		return err
	}
	var version []string
	if err := json.Unmarshal([]byte(info), &version); err != nil || len(version) != 2 {
		return fmt.Errorf("invalid client version response %q", info)
	}
	r.SQLite, r.Arch = version[0], version[1]
	r.Date = time.Now().UTC().Format(time.DateOnly)
	r.Schedule, r.Iterations = schedule, iterations
	count := rounds
	if smoke {
		count, r.Iterations = 1, 5
	}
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
	if err := verifyStatements(r.Database, r.Statements); err != nil {
		return err
	}
	for i := 0; i < count; i++ {
		if err := r.collectRound(exec, i); err != nil {
			return fmt.Errorf("%s round %d: %w", r.Database, i+1, err)
		}
	}
	if smoke {
		fmt.Println(r.Database, "preflight passed")
	}
	return nil
}

// collectRound commits a round only after every client has verified its final state.
func (r *report) collectRound(exec execute, round int) error {
	entries := make(map[string]run)
	for _, c := range clients {
		entries[c] = run{Round: round, Client: c, Results: make(map[string]sample)}
	}
	for _, op := range workloadOrder(round) {
		if r.Iterations == iterations {
			fmt.Printf("%s round %d/%d  %s\n", r.Database, round+1, rounds, op)
		}
		order := clientOrder(round, op)
		const script = `op=$1; n=$2; shift 2; for client do printf "%s " "$client"; models "$client" "$n" "$op"; done`
		args := []string{"sh", "-ec", script, "measure", op, fmt.Sprint(r.Iterations)}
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
			// Workers omit position. Only the orchestrator observes the actual order.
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
