package native

import (
	"context"
	"log/slog"
	"time"
)

// Observer starts a logical operation without exposing SQL, arguments or driver errors.
// A caller can pass the returned context to child spans. The bool reports success.
type Observer func(context.Context, Event) (context.Context, func(Event, time.Duration, bool))

// Logging emits a fixed set of fields without tenant IDs, shard names or bind parameters.
func Logging(log *slog.Logger) Observer {
	return func(ctx context.Context, _ Event) (context.Context, func(Event, time.Duration, bool)) {
		return ctx, func(e Event, elapsed time.Duration, ok bool) {
			log.LogAttrs(ctx, slog.LevelInfo, "database operation", slog.String("operation", e.Operation), slog.String("table", e.Table), slog.Bool("success", ok), slog.Int64("rows", e.Rows), slog.Duration("duration", elapsed))
		}
	}
}
