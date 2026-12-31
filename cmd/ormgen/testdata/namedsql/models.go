// Package native exercises generated SQL against the active driver.
package native

import (
	"encoding/json"
	clock "time"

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
	Labels json.RawMessage
}

// Fields keeps labels in one JSON column.
func (t Team) Fields(f orm.Fields) { f.Field(t.Labels).JSON() }

// TableName isolates joined records.
func (Team) TableName() string { return "fixture_teams" }

// Review shares its timestamp import with a named SQL parameter.
//
//orm:columns
type Review struct {
	ID        int64
	CreatedAt clock.Time
}

// TableName isolates typed timestamp bindings for each test run.
func (Review) TableName() string { return "fixture_reviews" }

// These application names force the generator to choose distinct import names.
var context, time, slices = "application", "application", "application"

// ormEmbeddedTeam reserves the default helper name for a reordered team scan.
var ormEmbeddedTeam = "application"

// new would change the selected row if generated code mistook this function for the builtin.
func new(id int64) *int64 {
	id++
	return &id
}
