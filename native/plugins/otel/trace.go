// Package otel connects native ORM operations to a caller-owned OpenTelemetry tracer.
package otel

import (
	"context"
	"time"

	"github.com/goforj/orm/native"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Observe creates client spans without recording bind arguments or raw errors.
func Observe(tracer trace.Tracer) native.Observer {
	return func(ctx context.Context, e native.Event) (context.Context, func(native.Event, time.Duration, bool)) {
		ctx, span := tracer.Start(ctx, "orm."+e.Operation, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("db.operation.name", e.Operation), attribute.String("db.collection.name", e.Table)))
		return ctx, func(result native.Event, _ time.Duration, success bool) {
			if !success {
				span.SetStatus(codes.Error, "operation failed")
			}
			span.SetAttributes(attribute.Int64("db.response.returned_rows", result.Rows))
			span.End()
		}
	}
}
