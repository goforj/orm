package main

import (
	"testing"

	"example.com/app/dashboard"
)

// TestByCheckStatus checks that two failed checks yield one complete Monitor.
func TestByCheckStatus(t *testing.T) {
	ctx := t.Context()
	db := openDashboard(t)
	monitors := db.Query[dashboard.Monitor]()
	// readme:begin by_status
	rows, err := monitors.
		ByCheckStatus("down").
		All(ctx)
	// readme:end by_status
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d monitors, want 1", len(rows))
	}
	var checkout dashboard.Monitor = rows[0]
	if checkout.Name != "Checkout" || checkout.LastStatus != "down" {
		t.Fatalf("unexpected monitor %+v", checkout)
	}

	rows, err = monitors.ByCheckStatus("up").All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "Checkout" || rows[1].Name != "Search" {
		t.Fatalf("unexpected monitors %+v", rows)
	}
}
