package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// turnSize gives each mixed workload turn four reads and one independently committed update.
const turnSize = 5

// turnClient keeps allocation counters private to each client even between turns.
type turnClient struct {
	name   string
	cmd    *exec.Cmd
	input  io.WriteCloser
	output io.ReadCloser
}

// stop reaps every process if any client fails during setup, timing or verification.
func (c turnClient) stop() {
	if c.cmd.ProcessState == nil {
		c.cmd.Process.Kill()
		c.cmd.Wait()
	}
}

// waitSignal accepts only the control byte, so log output cannot advance the schedule.
func waitSignal(from io.Reader, signal []byte) {
	must(io.ReadFull(from, signal))
	if signal[0] != 0 {
		panic("invalid turn acknowledgement")
	}
}

// exchange waits for a one-byte acknowledgement before letting another client run.
func exchange(to io.Writer, from io.Reader, signal []byte) {
	must(to.Write(signal))
	waitSignal(from, signal)
}

// runTurns validates the complete sequence before starting any worker.
func runTurns(op string, n int, order string, clients []string) []byte {
	size := len(clients)
	if n <= 0 || size == 0 || size > 10 || len(order) != (1+(n-1)/turnSize)*size {
		panic("invalid turn schedule")
	}
	for i := 0; i < len(order); i += size {
		var seen [10]bool
		for _, slot := range []byte(order[i : i+size]) {
			index := int(slot - '0')
			if index >= size || seen[index] {
				panic("invalid turn slot")
			}
			seen[index] = true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	binary := must(os.Executable())
	workers := make([]turnClient, size)
	for i, client := range clients {
		cmd := exec.CommandContext(ctx, binary, "slot", op, strconv.Itoa(n), client, strconv.Itoa(i))
		cmd.Stderr = os.Stderr
		workers[i] = turnClient{name: client, cmd: cmd}
	}
	return coordinateTurns(workers, order)
}

// coordinateTurns warms fixtures in order and verifies them only after all workers finish timing.
func coordinateTurns(workers []turnClient, order string) []byte {
	var token [1]byte
	for i := range workers {
		w := &workers[i]
		w.input = must(w.cmd.StdinPipe())
		w.output = must(w.cmd.StdoutPipe())
		if err := w.cmd.Start(); err != nil {
			panic(err)
		}
		defer w.stop()
		waitSignal(w.output, token[:])
	}
	// Keep fixture DDL and its immediate disk activity out of the first client's turn.
	time.Sleep(100 * time.Millisecond)
	for _, slot := range []byte(order) {
		w := workers[slot-'0']
		exchange(w.input, w.output, token[:])
	}
	var out bytes.Buffer
	for _, w := range workers {
		must(w.input.Write(token[:]))
		body := must(io.ReadAll(w.output))
		if err := w.cmd.Wait(); err != nil {
			panic(err)
		}
		fmt.Fprintf(&out, "%s %s\n", w.name, bytes.TrimSpace(body))
	}
	return out.Bytes()
}

// slotSource isolates writes even when a driver reconnects during a sample.
func slotSource(database, source string, index int) string {
	slot := strconv.Itoa(index)
	switch database {
	case "postgres":
		return source + "&search_path=models" + slot
	case "mysql", "mariadb":
		return strings.Replace(source, "/models?", "/models"+slot+"?", 1)
	}
	return source
}

// runSlot keeps the same connection and monotonic input sequence over all timed turns.
func runSlot(args []string) {
	op, n, client := args[0], must(strconv.Atoi(args[1])), args[2]
	source := slotSource(engine, dsn, must(strconv.Atoi(args[3])))
	var token [1]byte
	fixture := string(must(os.ReadFile(fixtureFile)))
	result := sample(client, op, n, fixture, source, func() {
		exchange(os.Stdout, os.Stdin, token[:])
	})
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{op: result}); err != nil {
		panic(err)
	}
}
