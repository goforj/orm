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
	if err := value.Scan(struct{}{}); err == nil {
		t.Fatal("unsupported driver value was accepted")
	}
}
