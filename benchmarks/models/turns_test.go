package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain lets the coordinator launch real sample processes using the test binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "slot" || os.Args[1] == "version") {
		main()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fault" {
		var token [1]byte
		for range must(strconv.Atoi(os.Args[2])) {
			exchange(os.Stdout, os.Stdin, token[:])
		}
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// TestRunTurns validates checksums, heap counters, and the last short turn on independent fixtures.
func TestRunTurns(t *testing.T) {
	t.Setenv("MODEL_ENGINE", "sqlite")
	clients := []string{"orm", "raw"}
	output := runTurns("mixed", 12, "011001", clients)
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	if len(lines) != len(clients) {
		t.Fatal(string(output))
	}
	for i, line := range lines {
		c, body, ok := bytes.Cut(line, []byte(" "))
		var result map[string]struct {
			Sum, NS, Allocs, Bytes int64
			State                  string
		}
		if !ok || string(c) != clients[i] || json.Unmarshal(body, &result) != nil {
			t.Fatal(string(line))
		}
		got := result["mixed"]
		if got.Sum != 65 || got.State != "2000/2001000/2/15/0" || got.NS <= 0 || got.Allocs <= 0 || got.Bytes < got.Allocs {
			t.Fatal(got)
		}
	}
}

// TestTurnBoundaries checks the clock and the separate process-wide counter window.
func TestTurnBoundaries(t *testing.T) {
	fixture := string(must(os.ReadFile("fixture.sql")))
	var waits time.Duration
	var buffers [][]byte
	start := time.Now()
	got := sample("raw", "update", 10, fixture, ":memory:", func() {
		begin := time.Now()
		size := 8 << 20
		if len(buffers) == 1 {
			size = 1 << 20
			time.Sleep(100 * time.Millisecond)
		}
		buffers = append(buffers, make([]byte, size))
		waits += time.Since(begin)
	})
	if len(buffers) != 3 || time.Duration(got["ns"].(int64)) > time.Since(start)-waits {
		t.Fatal("timed a handoff", len(buffers), got)
	}
	if bytes := got["bytes"].(uint64); bytes < 1<<20 || bytes >= 8<<20 {
		t.Fatal("expected only the allocation between timed turns", got)
	}
	runtime.KeepAlive(buffers)
}

// TestSlotSource checks that reconnects cannot silently switch to a neighbor's fixture.
func TestSlotSource(t *testing.T) {
	const mysql = "models:models@tcp(127.0.0.1:3306)/models?multiStatements=true"
	const postgres = "postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable"
	for _, test := range []struct{ db, source, want string }{
		{"postgres", postgres, postgres + "&search_path=models3"},
		{"mysql", mysql, "models:models@tcp(127.0.0.1:3306)/models3?multiStatements=true"},
		{"mariadb", mysql, "models:models@tcp(127.0.0.1:3306)/models3?multiStatements=true"},
		{"sqlite", ":memory:", ":memory:"},
	} {
		if value := slotSource(test.db, test.source, 3); value != test.want {
			t.Fatal(test.db, value)
		}
	}
}

// TestTurnFailure rejects partial measurements and malformed coordinator requests.
func TestTurnFailure(t *testing.T) {
	t.Setenv("MODEL_ENGINE", "sqlite")
	for name, run := range map[string]func(){
		"no clients":        func() { runTurns("delete", 5, "", nil) },
		"empty run":         func() { runTurns("delete", 0, "", []string{"orm"}) },
		"too many":          func() { runTurns("delete", 5, "01234567890", make([]string, 11)) },
		"short plan":        func() { runTurns("delete", 6, "01", []string{"raw", "orm"}) },
		"duplicate slot":    func() { runTurns("delete", 5, "00", []string{"raw", "orm"}) },
		"unknown slot":      func() { runTurns("delete", 5, "x", []string{"raw"}) },
		"interrupted":       func() { exchange(io.Discard, strings.NewReader(""), make([]byte, 1)) },
		"unexpected output": func() { waitSignal(strings.NewReader("x"), make([]byte, 1)) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted failed turn")
				}
			}()
			run()
		})
	}
}

// TestReapWorkers requires every started child to exit before a failed sample returns.
func TestReapWorkers(t *testing.T) {
	binary := must(os.Executable())
	for phase, replies := range map[string]int{"setup": 0, "timing": 1, "verification": 2} {
		t.Run(phase, func(t *testing.T) {
			workers := []turnClient{
				{cmd: exec.CommandContext(t.Context(), binary, "fault", "3")},
				{cmd: exec.CommandContext(t.Context(), binary, "fault", strconv.Itoa(replies))},
			}
			if replies == 2 {
				workers[0], workers[1] = workers[1], workers[0]
			}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted a failed sample")
				}
				for _, w := range workers {
					if w.cmd.ProcessState == nil {
						t.Error("worker was not reaped", w.cmd.Args)
					}
				}
			}()
			coordinateTurns(workers, "01")
		})
	}
}
