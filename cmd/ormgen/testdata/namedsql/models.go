// Package native exercises generated SQL against the active driver.
package native

import (
	"database/sql"
	"encoding/json"
	"net"
	clock "time"

	"example.com/app/payload"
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

// TeamProfile has a value type even when its database column permits NULL.
type TeamProfile struct{ Region string }

// Badges distinguishes NULL from an empty list.
type Badges []string

// Team is the optional side of a left join.
type Team struct {
	ID       int64
	Title    string
	Labels   json.RawMessage
	Secret   string
	Note     sql.NullString `db:"note"`
	Profile  TeamProfile
	Badges   Badges
	Address  net.IP
	Metadata payload.Data
	Office   *payload.Office
}

// Fields exercises logical JSON and compressed strings in the same join.
func (t Team) Fields(f orm.Fields) {
	f.Field(t.Labels).JSON()
	f.Field(t.Secret).Compress()
	f.Field(t.Profile).JSON()
	f.Field(t.Badges).Codec(payloadCodec)
	f.Field(t.Address).JSON()
	f.Field(t.Metadata).JSON()
	f.Field(t.Office).JSON()
}

// TableName isolates joined records.
func (Team) TableName() string { return "fixture_teams" }

// Review shares its timestamp import with a named SQL parameter.
//
//orm:columns
type Review struct {
	ID        int64
	CreatedAt clock.Time
	Day       clock.Time
	Alternate *clock.Time
	Published bool
	Approved  *bool
}

// TableName isolates typed timestamp bindings for each test run.
func (Review) TableName() string { return "fixture_reviews" }

// These application names force the generator to choose distinct import names.
var context, time, slices = "application", "application", "application"

// ormEmbeddedTeam reserves the default helper name for a reordered team scan.
var ormEmbeddedTeam = "application"

// _ormDate reserves the default name of the calendar date binding helper.
var _ormDate = "application"

// new would change the selected row if generated code mistook this function for the builtin.
func new(id int64) *int64 {
	id++
	return &id
}
