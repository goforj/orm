package prometheus

import (
	"strings"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"github.com/prometheus/client_golang/prometheus"
)

// TestRegistry verifies bounded labels and explicit duplicate registration errors.
func TestRegistry(t *testing.T) {
	registry := prometheus.NewRegistry()
	observe, err := Register(registry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Register(registry); err == nil {
		t.Fatal("duplicate accepted")
	}
	for _, ok := range []bool{true, false} {
		e := native.Event{Operation: "select", Route: native.Route{Table: "sensitive", Shard: "sensitive"}}
		_, finish := observe(t.Context(), e)
		finish(e, time.Second, ok)
	}
	m, err := registry.Gather()
	if err != nil || len(m) != 1 || len(m[0].Metric) != 2 || strings.Contains(m[0].String(), "sensitive") {
		t.Fatal(m, err)
	}
	for _, item := range m[0].Metric {
		if item.Histogram.GetSampleCount() != 1 {
			t.Fatal(item)
		}
	}
}
