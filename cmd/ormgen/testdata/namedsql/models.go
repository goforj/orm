// Package native exercises generated SQL against the active driver.
package native

import (
	"encoding/json"

	"goforj.dev/orm"
)

// Person stores a logical slice in one transformed column.
type Person struct {
	ID      int64
	Name    string
	TeamID  *int64
	Payload []string
}

// TableName isolates the table for each test run.
func (Person) TableName() string { return "fixture_people" }

// Fields exercises an application codec and both connection providers.
func (p Person) Fields(f orm.Fields) {
	f.Field(p.Payload).Codec(payloadCodec).Compress().Encrypt()
}

var payloadCodec payloadFormat

type payloadFormat struct{}

// Marshal serializes a logical value.
func (payloadFormat) Marshal(v any) ([]byte, error) { return json.Marshal(v) }

// Unmarshal restores a logical value.
func (payloadFormat) Unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

// Team is the optional side of a left join.
type Team struct {
	ID     int64
	Title  string
	Labels []string
}

// Fields keeps labels in one JSON column.
func (t Team) Fields(f orm.Fields) { f.Field(t.Labels).JSON() }

// TableName isolates joined records.
func (Team) TableName() string { return "fixture_teams" }
