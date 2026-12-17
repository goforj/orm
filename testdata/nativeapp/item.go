package audit

import (
	"database/sql/driver"
	"fmt"
	"strings"

	"goforj.dev/orm"
)

// Code requires its address to encode and decode the stored value.
type Code string

// Value makes an unencoded write distinguishable from a valid one.
func (c *Code) Value() (driver.Value, error) {
	if *c == "invalid" {
		return nil, fmt.Errorf("invalid code")
	}
	return "stored-" + string(*c), nil
}

// Scan rejects values that bypassed the encoder.
func (c *Code) Scan(src any) error {
	s, ok := src.(string)
	if !ok || !strings.HasPrefix(s, "stored-") {
		return fmt.Errorf("invalid stored code %v", src)
	}
	*c = Code(strings.TrimPrefix(s, "stored-"))
	return nil
}

// Label retains string predicates on a required pointer.
type Label string

// Count retains arithmetic on a required pointer.
type Count int64

// Value is an application helper, not a database encoder.
func (c *Count) Value() (int64, bool) { return int64(*c), true }

// StoredCode aliases a type whose encoder is defined on the pointer.
type StoredCode = Code

// Item keeps an optional code and a pointer to a required label.
//
//orm:columns
type Item struct {
	ID       int64
	Code     *Code
	Label    *Label
	Attempts *Count
	Literal  Code
	Required *StoredCode
}

// TableName maps the existing model without scaffolding it again.
func (Item) TableName() string { return "items" }

// WidgetKey has a distinct representation only when stored as a pointer.
type WidgetKey string

// Value makes accidental encoding of a value key select a different record.
func (k *WidgetKey) Value() (driver.Value, error) { return "stored-" + string(*k), nil }

// Widget uses an application-assigned value key.
//
//orm:columns
type Widget struct {
	ID   WidgetKey
	Name string
}

// TableName binds the assigned-key fixture.
func (Widget) TableName() string { return "widgets" }

// Units stores logical quantities in tenths.
type Units int64

// Value changes units, so adding raw SQL deltas would corrupt a quantity.
func (u *Units) Value() (driver.Value, error) { return int64(*u) * 10, nil }

// Scan restores the application's units.
func (u *Units) Scan(v any) error {
	raw, ok := v.(int64)
	if !ok || raw%10 != 0 {
		return fmt.Errorf("invalid stored quantity %v", v)
	}
	*u = Units(raw / 10)
	return nil
}

// Stock combines a decoded value key with a nullable encoded quantity.
//
//orm:columns
type Stock struct {
	ID        Code
	Quantity  *Units
	Bins      []Bin
	Movements []Movement
}

// TableName identifies the generated stock fixture.
func (Stock) TableName() string { return "stock" }

// Relationships exposes the encoded stock key on both direct and pivot paths.
func (s Stock) Relationships(r orm.Relations) {
	r.HasMany(Movement{}.StockID, s.Movements)
	r.ManyToMany(Bin{}, Placement{}.StockID, Placement{}.BinID, s.Bins)
}

// Bin exercises edits with the encoded key on the target side.
type Bin struct {
	ID     int64
	Stocks []Stock
}

// TableName identifies the storage bins.
func (Bin) TableName() string { return "bins" }

// Relationships exposes the reverse membership operation.
func (b Bin) Relationships(r orm.Relations) {
	r.ManyToMany(Stock{}, Placement{}.BinID, Placement{}.StockID, b.Stocks)
}

// Placement stores the physical representation of the stock key.
type Placement struct {
	StockID string
	BinID   int64
}

// TableName identifies the bridge.
func (Placement) TableName() string { return "placements" }

// Movement carries the same logical key as its owner.
type Movement struct {
	ID      int64
	StockID Code
}

// TableName identifies stock movements.
func (Movement) TableName() string { return "movements" }

// CounterID swaps two valid database keys so a missing conversion targets a neighbor.
type CounterID int64

// Value encodes a logical key only when the driver receives its address.
func (id *CounterID) Value() (driver.Value, error) { return 3 - int64(*id), nil }

// Scan restores the logical key from SQLite's integer representation.
func (id *CounterID) Scan(src any) error {
	n, ok := src.(int64)
	if !ok {
		return fmt.Errorf("unexpected counter key %T", src)
	}
	*id = CounterID(3 - n)
	return nil
}

// Counter exercises generated integer key accessors with a named scanner.
//
//orm:columns
type Counter struct {
	ID   CounterID
	Name string
}

// TableName lets sync discover the existing counter model.
func (Counter) TableName() string { return "counters" }
