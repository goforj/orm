package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// TestCompareRound runs one host-validated paired round only when explicitly requested.
func TestCompareRound(t *testing.T) {
	value := os.Getenv("MODEL_COMPARE_ROUND")
	if value == "" {
		t.Skip("set MODEL_COMPARE_ROUND to run a paired model round")
	}
	round := must(strconv.Atoi(value))
	n := must(strconv.Atoi(os.Getenv("MODEL_COMPARE_N")))
	op := os.Getenv("MODEL_COMPARE_OP")
	peer := os.Getenv("MODEL_COMPARE_PEER")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	clients := [4]struct{ binary, client, label string }{
		{"/usr/local/bin/models", "orm", "published"},
		{"/tmp/worktree", "orm", "worktree"},
		{"/usr/local/bin/models", "raw", "raw"},
		{"/usr/local/bin/models", peer, peer},
	}
	workers := make([]turnClient, len(clients))
	for slot, index := range compareSlots(round) {
		client := clients[index]
		cmd := exec.CommandContext(ctx, client.binary, "slot", op, strconv.Itoa(n), client.client, strconv.Itoa(slot))
		cmd.Stderr = os.Stderr
		workers[slot] = turnClient{name: client.label, cmd: cmd}
	}
	must(os.Stdout.Write(coordinateTurns(workers, compareOrder(round, n))))
}

// compareSlots rotates each client through every fixture slot over four rounds.
func compareSlots(round int) [4]int {
	var clients [4]int
	for slot, index := range [4]int{0, 1, 3, 2} {
		clients[slot] = (index + round) % 4
	}
	return clients
}

// compareOrder balances positions per round and directed carryover across twelve rounds.
func compareOrder(round, n int) string {
	var slots [4]byte
	for slot, client := range compareSlots(round) {
		slots[client] = byte('0' + slot)
	}
	order := make([]byte, 0, n/turnSize*4)
	for cycle := range n / turnSize {
		for _, position := range [4]int{0, 1, 3, 2} {
			client := (position + cycle) % 4
			// These twelve even permutations cover every directed client pair equally.
			client ^= round % 4
			if client != 0 {
				client = 1 + (client-1+round/4)%3
			}
			order = append(order, slots[client])
		}
	}
	return string(order)
}

// TestCompareSlots checks the Williams assignment and each client's fixture rotation.
func TestCompareSlots(t *testing.T) {
	want := [4][4]int{{0, 1, 3, 2}, {1, 2, 0, 3}, {2, 3, 1, 0}, {3, 0, 2, 1}}
	var visits [4][4]int
	for round := range 12 {
		got := compareSlots(round)
		if got != want[round%4] {
			t.Fatalf("round %d: slots %v, want %v", round, got, want[round%4])
		}
		for slot, client := range got {
			visits[client][slot]++
		}
	}
	for client, counts := range visits {
		for slot, count := range counts {
			if count != 3 {
				t.Fatalf("client %d slot %d: %d visits, want 3", client, slot, count)
			}
		}
	}
}

// TestCompareOrder checks every supported size without starting benchmark workers.
func TestCompareOrder(t *testing.T) {
	for n := 20; n <= 1000; n += 20 {
		var carryover [4][4]int
		for round := range 12 {
			slots := compareSlots(round)
			order := compareOrder(round, n)
			if len(order) != n/turnSize*4 {
				t.Fatalf("n=%d round=%d: order has %d turns", n, round, len(order))
			}
			var positions [4][4]int
			previous := -1
			for cycle := range n / turnSize {
				var seen [4]bool
				for position := range 4 {
					slot := order[cycle*4+position] - '0'
					if slot >= 4 {
						t.Fatalf("n=%d round=%d: invalid slot %d", n, round, slot)
					}
					client := slots[slot]
					if seen[client] || client == previous {
						t.Fatalf("n=%d round=%d cycle=%d: duplicate or consecutive client %d", n, round, cycle, client)
					}
					seen[client] = true
					positions[client][position]++
					if previous >= 0 {
						carryover[previous][client]++
					}
					previous = client
				}
			}
			for client, counts := range positions {
				for position, count := range counts {
					if count != n/20 {
						t.Fatalf("n=%d round=%d client=%d position=%d: %d turns", n, round, client, position, count)
					}
				}
			}
		}
		for from := range 4 {
			for to := range 4 {
				want := 0
				if from != to {
					want = n/turnSize*4 - 1
				}
				if carryover[from][to] != want {
					t.Fatalf("n=%d carryover %d to %d: %d, want %d", n, from, to, carryover[from][to], want)
				}
			}
		}
	}
}
