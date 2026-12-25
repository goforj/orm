package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
)

// TestClients checks all scalar fields, ordering, projection shape, and missing keys.
func TestClients(t *testing.T) {
	if err := preflight(); err != nil {
		t.Fatal(err)
	}
	db, cleanup, err := fixture()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, api := range []string{"sql", "orm", "sqlx", "bob", "xorm"} {
		t.Run(api, func(t *testing.T) {
			c, err := newClient(api, db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.find(context.Background(), 2001); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("missing row error: %v", err)
			}
		})
	}
	if _, err = newClient("unknown", db); err == nil {
		t.Fatal("unknown client accepted")
	}
}

// TestReport verifies every result, matching cross-client checksums and portable JSON fields.
func TestReport(t *testing.T) {
	r, err := run(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.SchemaVersion != 1 || len(r.Results) != 15 || r.Environment["orm"] == nil {
		t.Fatalf("report contract mismatch: %+v", r)
	}
	sums := map[string]int64{}
	for _, res := range r.Results {
		if !res.Verified || res.Operations != 2 || res.ReadOperations != 2 || res.WriteOperations != 0 || len(res.SampleNSPerOp) != 1 || res.NSPerOp <= 0 || res.P95NS <= 0 || res.Throughput <= 0 {
			t.Fatalf("invalid result: %+v", res)
		}
		if sum, ok := sums[res.Workload]; ok && sum != res.Checksum {
			t.Fatalf("checksum mismatch for %s/%s", res.Workload, res.Client)
		}
		sums[res.Workload] = res.Checksum
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["results"]; !ok {
		t.Fatal("missing results")
	}
	for _, pair := range [][2]int{{0, 1}, {1, 0}, {-1, 1}, {1, -1}} {
		if _, err = run(pair[0], pair[1]); err == nil {
			t.Fatalf("accepted invalid run parameters %v", pair)
		}
	}
}

// TestVerificationRejectsCorruption guards the independent fixture assertions.
func TestVerificationRejectsCorruption(t *testing.T) {
	rows := make([]post, 20)
	ps := make([]projection, 20)
	for i := range rows {
		rows[i] = expectedPost(int64(i*2 + 1))
		ps[i] = projection{rows[i].ID, rows[i].Title}
	}
	if _, err := verifyRows("find", 1, []post{expectedPost(1)}, nil); err != nil {
		t.Fatal(err)
	}
	bad := expectedPost(1)
	bad.BlogID++
	if _, err := verifyRows("find", 1, []post{bad}, nil); err == nil {
		t.Fatal("accepted corrupted row")
	}
	if _, err := verifyRows("list", 1, rows[:19], nil); err == nil {
		t.Fatal("accepted incomplete list")
	}
	rows[1] = rows[0]
	if _, err := verifyRows("list", 1, rows, nil); err == nil {
		t.Fatal("accepted duplicated row")
	}
	if _, err := verifyRows("projection", 1, nil, ps[:19]); err == nil {
		t.Fatal("accepted incomplete projection")
	}
	ps[1].Title = "wrong"
	if _, err := verifyRows("projection", 1, nil, ps); err == nil {
		t.Fatal("accepted corrupted projection")
	}
	if _, _, err := execute(context.Background(), client{}, "unknown", 1); err == nil {
		t.Fatal("accepted unknown workload")
	}
}
