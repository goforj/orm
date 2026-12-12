package otel

import (
	"context"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type captured struct {
	noop.Span
	closed bool
	status codes.Code
}
type recorder struct {
	noop.Tracer
	span *captured
	name string
}

// Start records the span that should be passed to child reads.
func (r *recorder) Start(ctx context.Context, name string, _ ...trace.SpanStartOption) (context.Context, trace.Span) {
	r.name = name
	r.span = &captured{}
	return trace.ContextWithSpan(ctx, r.span), r.span
}

// End marks completion for both normal and rejected writes.
func (s *captured) End(...trace.SpanEndOption) { s.closed = true }

// SetStatus captures the sanitized status code.
func (s *captured) SetStatus(c codes.Code, _ string) { s.status = c }

// TestObserve verifies context propagation without installing a global provider.
func TestObserve(t *testing.T) {
	r := &recorder{}
	for _, ok := range []bool{true, false} {
		e := native.Event{Operation: "create", Route: native.Route{Table: "checks", Shard: "sensitive"}}
		ctx, end := Observe(r)(t.Context(), e)
		if r.name != "orm.create" || trace.SpanFromContext(ctx) != r.span {
			t.Fatal(r.name)
		}
		end(e, time.Millisecond, ok)
		if !r.span.closed || (r.span.status == codes.Error) == ok {
			t.Fatal(r.span)
		}
	}
}
