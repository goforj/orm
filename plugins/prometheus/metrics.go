// Package prometheus exports bounded native ORM metrics to an application registry.
package prometheus

import (
	"context"
	"time"

	"github.com/goforj/orm"
	"github.com/prometheus/client_golang/prometheus"
)

// Register returns a duration histogram whose counts include failures.
// Share the resulting observer across pools in the same registry.
func Register(registry prometheus.Registerer) (orm.Observer, error) {
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "goforj_orm_operation_seconds", Help: "Time spent in a logical ORM operation, including child loads."}, []string{"operation", "result"})
	if err := registry.Register(duration); err != nil {
		return nil, err
	}
	return func(ctx context.Context, _ orm.Event) (context.Context, func(orm.Event, time.Duration, bool)) {
		return ctx, func(e orm.Event, elapsed time.Duration, ok bool) {
			result := "success"
			if !ok {
				result = "error"
			}
			duration.WithLabelValues(e.Operation, result).Observe(elapsed.Seconds())
		}
	}, nil
}
