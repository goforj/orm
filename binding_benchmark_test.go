package orm

import (
	"reflect"
	"slices"
	"testing"
)

// BenchmarkScalarKeySet measures predicate capture without SQL compilation or driver latency.
func BenchmarkScalarKeySet(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	ids := make([]int64, 64)
	for i := range ids {
		ids[i] = int64(i + 1000)
	}
	b.ReportAllocs()
	for b.Loop() {
		q := start(d).WhereIn("id", ids).Query
		if q.err != nil || len(q.filters[0].args) != len(ids) {
			b.Fatal(q.err)
		}
	}
}

// TestScalarBindings checks built-in arguments alongside mutable data and a named string codec.
func TestScalarBindings(t *testing.T) {
	values := []any{nil, int(1), int8(2), int16(3), int32(4), int64(5), uint(6), uint8(7), uint16(8), uint32(9), uint64(10), float32(11), float64(12), "key", true}
	data := []byte("value")
	args := predicateArgs(append(slices.Clone(values), data, roundTripKey("id")))
	data[0] = 'X'
	if !reflect.DeepEqual(args[:len(values)], values) || string(args[len(values)].([]byte)) != "value" {
		t.Fatal(args)
	}
	key, ok := args[len(values)+1].(*roundTripKey)
	if !ok || *key != "id" {
		t.Fatal(args)
	}
}
