package orm

import (
	"context"
	"testing"
	"time"
)

// TestObserverPanic keeps enclosing spans accurate even when another observer fails.
func TestObserverPanic(t *testing.T) {
	for _, stage := range []string{"begin", "operation", "hook", "end"} {
		t.Run(stage, func(t *testing.T) {
			finished := 0
			outer := func(ctx context.Context, _ Event) (context.Context, func(Event, time.Duration, bool)) {
				return ctx, func(_ Event, _ time.Duration, ok bool) {
					finished++
					if ok {
						t.Error("reported success during panic")
					}
				}
			}
			inner := func(ctx context.Context, _ Event) (context.Context, func(Event, time.Duration, bool)) {
				if stage == "begin" {
					panic(stage)
				}
				return ctx, func(Event, time.Duration, bool) {
					if stage == "end" {
						panic(stage)
					}
				}
			}
			hooks := Hooks{Observe: func(_ Event, _ time.Duration, err error) {
				if stage == "hook" {
					panic(stage)
				}
				if stage == "operation" && err == nil {
					t.Error("hook missed panic")
				}
			}}
			db := DB{cfg: &Config{Observers: []Observer{outer, inner}, Hooks: hooks}}
			defer func() {
				if got := recover(); got != stage || finished != 1 {
					t.Fatalf("panic %v, finished %d", got, finished)
				}
			}()
			_ = db.run(t.Context(), "accounts", "select", false, false, func(context.Context, DB, *Event) error {
				if stage == "operation" {
					panic(stage)
				}
				return nil
			})
		})
	}
}

// TestOperationObservers checks that every observer sees the final outcome and row count.
func TestOperationObservers(t *testing.T) {
	for _, mode := range []string{"none", "hook", "observer", "both"} {
		t.Run(mode, func(t *testing.T) {
			for _, outcome := range []error{nil, context.Canceled} {
				cfg := &Config{}
				want := Event{Route: Route{Table: "items", Shard: "east"}, Operation: "select", Rows: 3}
				var completed, expected int
				if mode == "observer" || mode == "both" {
					expected++
					cfg.Observers = []Observer{func(ctx context.Context, initial Event) (context.Context, func(Event, time.Duration, bool)) {
						if initial.Rows != 0 {
							t.Fatal(initial)
						}
						return ctx, func(got Event, _ time.Duration, ok bool) {
							completed++
							if got != want || ok != (outcome == nil) {
								t.Fatal(got, ok)
							}
						}
					}}
				}
				if mode == "hook" || mode == "both" {
					expected++
					cfg.Hooks.Observe = func(got Event, _ time.Duration, err error) {
						completed++
						if got != want || err != outcome {
							t.Fatal(got, err)
						}
					}
				}
				db := DB{cfg: cfg, shard: "east"}
				err := db.run(t.Context(), "items", "select", false, false, func(_ context.Context, d DB, event *Event) error {
					if !d.pinned {
						t.Fatal("unresolved operation")
					}
					event.Rows = 3
					return outcome
				})
				if completed != expected || err != outcome {
					t.Fatal(completed, expected, err)
				}
			}
		})
	}
}
