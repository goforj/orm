package orm

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

// bytesCodec returns borrowed memory to verify ownership at the provider boundary.
type bytesCodec struct{ err error }

// Marshal returns the original input so a mutating compressor would expose a missing copy.
func (c bytesCodec) Marshal(value any) ([]byte, error) { return value.([]byte), c.err }

// Unmarshal writes before reporting failure so partial updates are observable.
func (c bytesCodec) Unmarshal(data []byte, target any) error { *target.(*[]byte) = data; return c.err }

// TestSerializationErrors ensures that invalid rules and incomplete decodes fail closed.
func TestSerializationErrors(t *testing.T) {
	f := FieldStorage{}
	var absent *bytesCodec
	codec := bytesCodec{}
	for _, rule := range []FieldStorage{
		f.JSON().JSON(), f.Codec(nil), f.Codec(absent), f.Codec(codec).JSON(),
		f.JSON().Codec(codec), f.Compress().JSON(), f.Encrypt().Codec(codec),
	} {
		if _, err := rule.resolve(&Config{}); err == nil {
			t.Fatal("invalid serializer accepted")
		}
	}
	failure := errors.New("conversion failed")
	bad := f.Codec(bytesCodec{failure})
	if _, err := bad.encode([]byte("value")); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	out := []byte("original")
	if err := bad.unmarshal([]byte("partial"), true, &out); !errors.Is(err, failure) || string(out) != "original" {
		t.Fatal(out, err)
	}
	if _, err := f.JSON().encode(make(chan int)); err == nil {
		t.Fatal("unsupported JSON accepted")
	}
	for _, target := range []any{nil, 1, (*int)(nil)} {
		if err := f.JSON().unmarshal(nil, true, target); err == nil {
			t.Fatal("bad destination")
		}
	}
	if err := f.JSON().unmarshal(nil, false, new(int)); err == nil {
		t.Fatal("NULL assigned to integer")
	}
}

// TestSerializationFormats exercises both byte and text transports.
func TestSerializationFormats(t *testing.T) {
	codec := bytesCodec{}
	input := []byte("test")
	for _, binary := range []bool{true, false} {
		base := FieldStorage{Binary: binary}
		for _, rule := range []FieldStorage{base.JSON(), base.JSON().Compress(byteProvider{}).Encrypt(byteProvider{}), base.Codec(codec).Compress(byteProvider{})} {
			stored, err := rule.encode(input)
			if err != nil || !bytes.Equal(input, []byte("test")) {
				t.Fatal(input, err)
			}
			var result []byte
			if err := (storageTarget{storage: rule, target: &result}).scanTestValue(stored); err != nil || !bytes.Equal(input, result) {
				t.Fatal(result, err)
			}
		}
	}
	f := FieldStorage{}.JSON()
	for _, value := range []any{nil, []byte(nil), map[string]string(nil), (*string)(nil)} {
		if v, err := f.encode(value); err != nil || v != nil {
			t.Fatal(v, err)
		}
	}
	dest := map[string]int{"stale": 1}
	if err := f.unmarshal([]byte(`{"current":2}`), true, &dest); err != nil || !reflect.DeepEqual(dest, map[string]int{"current": 2}) {
		t.Fatal(dest, err)
	}
}

// TestSerializedMapping detects stale rules even on two non-comparable fields of the same type.
func TestSerializedMapping(t *testing.T) {
	type record struct{ A, B map[string]any }
	f := FieldStorage{}.JSON()
	m := Model[record]{
		Columns: []string{"a", "b"},
		Bind:    func(r *record, d []any) { d[0] = &r.A; d[1] = &r.B },
		Storage: map[string]FieldStorage{"a": f, "b": f.Encrypt()},
	}
	if m.WithStorage(func(r *record, f Fields) { f.Field(r.B).JSON(); f.Field(r.A).JSON().Encrypt() }).storageChecked {
		t.Fatal("swapped rules")
	}
	if !m.WithStorage(func(r *record, f Fields) { f.Field(r.B).JSON().Encrypt(); f.Field(r.A).JSON() }).storageChecked {
		t.Fatal("reordered rules")
	}
	for _, ptr := range []any{new(bool), new(int), new(uint), new(float64), new([1]string), new(any), new(time.Time), new(struct {
		hidden int
		Public bool
	})} {
		v := reflect.ValueOf(ptr).Elem()
		if !markField(v) || v.IsZero() {
			t.Fatalf("missing marker for %T", ptr)
		}
	}
	for _, ptr := range []any{new(chan int), new(error), new(struct{}), new([0]string)} {
		if markField(reflect.ValueOf(ptr).Elem()) {
			t.Fatalf("unexpected marker for %T", ptr)
		}
	}
}

// jsonAlias requires an addressable field to apply its storage format.
type jsonAlias struct{ Value string }

// MarshalJSON exposes whether a value field used its pointer receiver.
func (a *jsonAlias) MarshalJSON() ([]byte, error) { return json.Marshal(a.Value) }

// UnmarshalJSON accepts only the representation produced by MarshalJSON.
func (a *jsonAlias) UnmarshalJSON(data []byte) error { return json.Unmarshal(data, &a.Value) }

// TestJSONPointerMethods keeps value and pointer fields consistent across writes.
func TestJSONPointerMethods(t *testing.T) {
	field := FieldStorage{}.JSON()
	input := jsonAlias{Value: "stored"}
	for _, value := range []any{input, &input} {
		got, err := field.encode(value)
		if err != nil || got != `"stored"` {
			t.Fatalf("%T stored %v: %v", value, got, err)
		}
		var out jsonAlias
		if err := field.unmarshal([]byte(got.(string)), true, &out); err != nil || out != input {
			t.Fatal(out, err)
		}
	}
}

// TestCodecProjectionType rejects incompatible destinations before the provider type assertion.
func TestCodecProjectionType(t *testing.T) {
	field := FieldStorage{goType: reflect.TypeFor[[]byte]()}.Codec(bytesCodec{})
	var wrong string
	if err := field.unmarshal([]byte("payload"), true, &wrong); err == nil {
		t.Fatal("accepted a string projection for a byte codec")
	}
	var optional *[]byte
	if err := field.unmarshal([]byte("payload"), true, &optional); err != nil || optional == nil || string(*optional) != "payload" {
		t.Fatal(optional, err)
	}
}
