package orm

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"testing"
)

// TestScalarListCapture checks that sharing the type check never shares the caller's input.
func TestScalarListCapture(t *testing.T) {
	model := Model[int]{Columns: []string{"key"}}
	key := BindColumn[int, int64](&model, 0)
	ids := []int64{300, 400, 300}
	in, outside, between := key.In(ids...), key.NotIn(ids...), key.Between(ids[0], ids[1])
	clear(ids)
	want := []any{int64(300), int64(400), int64(300)}
	if !reflect.DeepEqual(in.args, want) || !reflect.DeepEqual(outside.args, want) || !reflect.DeepEqual(between.args, want[:2]) {
		t.Fatal(in.args, outside.args, between.args)
	}
	if len(key.In().args) != 0 || len(key.NotIn().args) != 0 {
		t.Fatal("an empty list acquired a binding")
	}
	nullable := BindNullableColumn[int, string](&model, 0)
	if got := nullable.In("left", "right").args; !reflect.DeepEqual(got, []any{"left", "right"}) {
		t.Fatal(got)
	}

	// A mapping may change between calls. Serialized values must bypass pointer encoders.
	names := BindPointerColumn[int, storedLabel](&model, 0)
	before := names.In("east", "west")
	model.Storage = map[string]FieldStorage{"key": FieldStorage{}.JSON()}
	after := names.In("east", "west")
	for i, label := range []storedLabel{"east", "west"} {
		v, err := driver.DefaultParameterConverter.ConvertValue(before.args[i])
		if err != nil || v != "stored-"+string(label) || after.args[i] != label {
			t.Fatal(i, v, after.args[i], err)
		}
	}
	if got := key.In(42, 50).args; !reflect.DeepEqual(got, []any{int64(42), int64(50)}) {
		t.Fatal(got)
	}
}

// TestNamedListCapture keeps pointer codecs on named scalars and defers their errors until binding.
func TestNamedListCapture(t *testing.T) {
	model := Model[int]{Columns: []string{"key"}}
	key := BindColumn[int, roundTripKey](&model, 0)
	args := key.In("first", "error").args
	if got, err := driver.DefaultParameterConverter.ConvertValue(args[0]); err != nil || got != ":first" {
		t.Fatal(got, err)
	}
	if _, err := driver.DefaultParameterConverter.ConvertValue(args[1]); err == nil {
		t.Fatal("expected the second encoder to fail")
	}
}

// TestInterfaceListCapture keeps a scalar first value from hiding a mutable or encoded operand.
func TestInterfaceListCapture(t *testing.T) {
	model := Model[int]{Columns: []string{"key"}}
	key := BindColumn[int, any](&model, 0)
	for _, first := range []any{"plain", nil} {
		data := []byte("old")
		values := key.In(first, data, roundTripKey("next"))
		data[0] = 'X'
		if values.args[0] != first || !reflect.DeepEqual(values.args[1], []byte("old")) {
			t.Fatal(values.args)
		}
		if got := values.args[2]; got != roundTripKey("next") {
			t.Fatal(got)
		}
	}
}

// TestPointerOperandCapture preserves the concrete encoder and owns each mutable payload.
func TestPointerOperandCapture(t *testing.T) {
	model := Model[int]{Columns: []string{"key"}}
	key := BindPointerColumn[int, binaryCode](&model, 0)
	code := binaryCode("east")
	eq, set, in := key.Eq(code), key.Set(code), key.In(code, nil, binaryCode{})
	code[0] = 'X'
	for _, arg := range []any{eq.args[0], set.value, in.args[0]} {
		got, err := driver.DefaultParameterConverter.ConvertValue(arg)
		if err != nil || !reflect.DeepEqual(got, []byte(":east")) {
			t.Fatal(got, err)
		}
	}
	if *in.args[1].(*binaryCode) != nil || *in.args[2].(*binaryCode) == nil {
		t.Fatal("lost nil or empty bytes")
	}
	data := []byte("old")
	value := sql.Null[[]byte]{V: data, Valid: true}
	null := BindPointerColumn[int, sql.Null[[]byte]](&model, 0)
	saved, condition := null.Set(value), null.Eq(value)
	data[0] = 'X'
	value.Valid = false
	for _, arg := range []any{saved.value, condition.args[0]} {
		got, err := driver.DefaultParameterConverter.ConvertValue(arg)
		if err != nil || !reflect.DeepEqual(got, []byte("old")) {
			t.Fatal(got, err)
		}
	}
	dynamic := BindPointerColumn[int, any](&model, 0)
	buffer := []byte("input")
	captured := dynamic.Set(buffer)
	buffer[0] = 'X'
	if !reflect.DeepEqual(captured.value, []byte("input")) || dynamic.Set(nil).value != nil {
		t.Fatal(captured.value)
	}
}

// BenchmarkTypedListCapture separates snapshot work from SQL execution and network latency.
func BenchmarkTypedListCapture(b *testing.B) {
	model := Model[int]{Columns: []string{"key"}}
	key := BindColumn[int, int64](&model, 0)
	values := make([]int64, 200)
	for i := range values {
		values[i] = int64(i + 1000)
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := key.In(values...).args; len(got) != len(values) || got[0] != values[0] {
			b.Fatal(got)
		}
	}
}

// BenchmarkPointerOperandCapture tracks copies needed to preserve a named scalar's pointer encoder.
func BenchmarkPointerOperandCapture(b *testing.B) {
	model := Model[int]{Columns: []string{"label"}}
	label := BindPointerColumn[int, storedLabel](&model, 0)
	b.ReportAllocs()
	for b.Loop() {
		if got := label.Set("west").value; *got.(*storedLabel) != "west" {
			b.Fatal(got)
		}
	}
}
