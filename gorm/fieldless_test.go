package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/goforj/orm/gorm/examples/fieldless"
	"gorm.io/gorm"
)

// checkFieldless exercises the alternative API on the same 300 monitors and single failed check.
func checkFieldless(t *testing.T, db *gorm.DB, reads *int) {
	t.Helper()
	ctx := t.Context()
	s := fieldless.NewStore(db)
	*reads = 0
	monitors, err := s.Monitors.All(ctx)
	if err != nil || len(monitors) != 300 || *reads != 1 {
		t.Fatalf("plain monitors: count=%d reads=%d err=%v", len(monitors), *reads, err)
	}
	all, err := s.Monitors.ChecksByMonitor(ctx, monitors)
	if err != nil || len(all) != 300 || *reads != collectionReads(db, 1) {
		t.Fatalf("batched checks: groups=%d reads=%d err=%v", len(all), *reads, err)
	}
	first, second := monitors[0], monitors[1]
	history := all[first.ID]
	if len(history) != 1 || history[0].MonitorID != first.ID || all[second.ID] == nil || len(all[second.ID]) != 0 {
		t.Fatal("unexpected histories", history, all[second.ID])
	}
	*reads = 0
	checks, err := s.Monitors.Checks(ctx, first.ID)
	if err != nil || len(checks) != 1 || checks[0].ID != history[0].ID || *reads != 1 {
		t.Fatal("single monitor", checks, err, *reads)
	}
	owner, err := s.Monitors.ByID(ctx, checks[0].MonitorID)
	if err != nil || owner != first || *reads != 2 {
		t.Fatal("inverse monitor", owner, err, *reads)
	}
	empty, err := s.Monitors.ChecksByMonitor(ctx, nil)
	if err != nil || len(empty) != 0 || *reads != 2 {
		t.Fatal("empty batch", empty, err, *reads)
	}
	absent, err := s.Monitors.Checks(ctx, 100000)
	if err != nil || absent == nil || len(absent) != 0 || *reads != 3 {
		t.Fatal("unknown owner ID", absent, err, *reads)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if checks, err = s.Monitors.Checks(canceled, first.ID); !errors.Is(err, context.Canceled) || checks != nil {
		t.Fatal("canceled read", checks, err)
	}
	sentinel := errors.New("rollback")
	err = s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.Checks.Insert(ctx, &fieldless.Check{MonitorID: second.ID, Status: "pending"}); err != nil {
			return err
		}
		checks, err := s.Monitors.Checks(ctx, second.ID)
		if err != nil || len(checks) != 1 || checks[0].Status != "pending" {
			t.Fatalf("transactional history: %v %v", checks, err)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	checks, err = s.Monitors.Checks(ctx, second.ID)
	if err != nil || checks == nil || len(checks) != 0 {
		t.Fatal("rolled back history", checks, err)
	}
	// The rollback preserves the fixture while exercising a real child-query failure.
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DROP TABLE monitor_checks").Error; err != nil {
			return err
		}
		groups, err := fieldless.NewStore(tx).Monitors.ChecksByMonitor(ctx, []fieldless.Monitor{first, second})
		if err == nil || groups != nil {
			t.Fatal("failed read", groups, err)
		}
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
}
