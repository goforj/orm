package audit

import (
	"database/sql/driver"
	"fmt"
	"strings"
)

// Code requires its address to encode and decode the stored value.
type Code string

// Value makes an unencoded write distinguishable from a valid one.
func (c *Code) Value() (driver.Value, error) {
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
