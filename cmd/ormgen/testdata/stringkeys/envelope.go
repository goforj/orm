package catalog

import (
	"database/sql/driver"
	"errors"
	"fmt"
)

// Envelope carries a label in the legacy length-prefixed snapshot format.
type Envelope struct {
	Label string
}

// Scan validates the persisted frame before exposing its label.
func (e *Envelope) Scan(src any) error {
	raw, ok := src.([]byte)
	if !ok || len(raw) == 0 || int(raw[0]) != len(raw)-1 {
		return errors.New("invalid envelope frame")
	}
	e.Label = string(raw[1:])
	return nil
}

// Value preserves the wire format for existing readers.
func (e Envelope) Value() (driver.Value, error) {
	if len(e.Label) > 255 {
		return nil, fmt.Errorf("envelope label exceeds 255 bytes")
	}
	return append([]byte{byte(len(e.Label))}, e.Label...), nil
}

// SnapshotContentUpdate selects the mutable representation without rewriting the amount.
type SnapshotContentUpdate struct {
	Encoded Envelope
	Payload string
}

// MembershipRoleUpdate restricts each membership edit to the role on its composite key.
type MembershipRoleUpdate struct{ Role string }

// DeviceLabelUpdate exercises per-record edits keyed by the mapped slug column.
type DeviceLabelUpdate struct{ Label string }
