package catalog

import "testing"

// TestColumns distinguishes absent nested pointers from present SQL NULL.
func TestColumns(t *testing.T) {
	v := DeviceEditUpdate{Label: Label{Name: "edge"}}
	var d Device
	if cols := v.ORMColumns(&d); len(cols) != 1 || cols["display_name"] != "edge" {
		t.Fatal(cols)
	}
	v.Name = &Name{}
	if cols := v.ORMColumns(&d); len(cols) != 2 || cols["active"] != int64(0) {
		t.Fatal(cols)
	}
	v.Owner = &Owner{}
	if cols := v.ORMColumns(&d); len(cols) != 3 || cols["owner_id"] != (*int64)(nil) {
		t.Fatal(cols)
	}
}
