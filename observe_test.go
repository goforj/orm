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
