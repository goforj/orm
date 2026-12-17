package orm

import (
	"bytes"
	"testing"
)

// TestBinaryValue checks conversions shared by full models and scalar projections.
func TestBinaryValue(t *testing.T) {
	var value binaryValue
	source := []byte{1, 2}
	if err := value.Scan(source); err != nil {
		t.Fatal(err)
	}
	source[0] = 9
	if !bytes.Equal(value, []byte{1, 2}) {
		t.Fatal("driver buffer was retained", value)
	}
	if err := value.Scan("text"); err != nil || string(value) != "text" {
		t.Fatal(value, err)
	}
	for _, empty := range []any{[]byte(nil), []byte{}, ""} {
		if err := value.Scan(empty); err != nil || value == nil || len(value) != 0 {
			t.Fatalf("empty %T: %#v, %v", empty, value, err)
		}
	}
	if err := value.Scan(nil); err != nil || value != nil {
		t.Fatalf("NULL: %#v, %v", value, err)
	}
	if err := value.Scan(int64(42)); err != nil || string(value) != "42" {
		t.Fatal(value, err)
	}
	if err := value.Scan(struct{}{}); err == nil {
		t.Fatal("unsupported driver value was accepted")
	}
}

// TestBinaryDestinations checks ownership, custom scanners and optional fields.
func TestBinaryDestinations(t *testing.T) {
	type payload []byte
	var named payload
	var optional *payload
	var custom binaryCode
	var customPtr *binaryCode
	dest := []any{&named, &optional, &custom, &customPtr, nil}
	var columns binaryColumns
	columns.bind(dest)
	if dest[2] != &custom || dest[3] != &customPtr || dest[4] != nil {
		t.Fatal("overrode user binding")
	}
	first, second := dest[0].(binaryTarget), dest[1].(binaryTarget)
	source := []byte{1}
	if err := first.Scan(source); err != nil {
		t.Fatal(err)
	}
	source[0] = 2
	if !bytes.Equal(named, []byte{1}) {
		t.Fatal(named)
	}
	if err := second.Scan([]byte(nil)); err != nil || optional == nil || *optional == nil {
		t.Fatal(optional, err)
	}
	previous := optional
	if err := second.Scan("new"); err != nil || optional == previous || len(*previous) != 0 {
		t.Fatal(optional, err)
	}
	if err := second.Scan(nil); err != nil || optional != nil {
		t.Fatal(optional, err)
	}
	if err := first.Scan(struct{}{}); err == nil {
		t.Fatal("invalid binary input")
	}
}
