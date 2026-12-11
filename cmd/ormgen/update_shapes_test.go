package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestUpdateShapes validates app-owned struct declarations, including nested and mismatched fields.
func TestUpdateShapes(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"type DeviceStatusUpdate struct{ Name string }", ""},
		{`import time "example.com/other"; type DeviceStatusUpdate struct{ At time.Time }`, "standard time"},
		{"type DeviceStatusUpdate struct{ Typo string }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ ID int64 }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ Legs []Leg }", "not a writable field"},
		{"type DeviceStatusUpdate struct{ Name int }", "requires string"},
		{"type DeviceStatusUpdate struct{}", "no writable fields"},
		{"type DeviceStatusUpdate struct{ DeviceStatusUpdate }", "recursive"},
		{"type DeviceStatusUpdate struct{ Other }", "local, non-generic"},
		{"type DeviceStatusUpdate struct{ *Other }", "by value"},
		{"type DeviceStatusUpdate[T any] struct{ Name T }", "non-generic"},
		{"type DeviceStatusUpdate = struct{ Name string }", "struct definition"},
		{"type Base struct{ Name string }; type DeviceStatusUpdate struct{ Base; Name string }", "ambiguous"},
		{"type DeviceStatusUpdate struct{ Name string }; func (*DeviceStatusUpdate) ORMColumns(){}", "already exists"},
		{"type DeviceStatusUpdate struct{ ORMColumns string }", "conflicts with generated method"},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "models.go", "package devices\n"+tc.body, 0)
		if err != nil {
			t.Fatal(err)
		}
		models := []model{{Name: "Device", Fields: []field{{Name: "Name", Kind: "scalar", Type: "string", SQL: "display_name"}, {Name: "Legs", Kind: "many"}}}}
		err = discoverUpdates(fset, file, models)
		if tc.want == "" {
			if err != nil || len(models[0].Updates) != 1 || models[0].Updates[0].Fields[0].SQL != "display_name" {
				t.Fatal(tc.body, models, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.body, tc.want, err)
		}
	}
}
