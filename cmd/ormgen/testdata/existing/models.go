// Package existing exercises schema sync on handwritten models with custom SQL bindings.
package existing

import (
	"database/sql"
	"database/sql/driver"
	"fmt"

	"goforj.dev/orm"
)

// Code preserves an application's custom SQL conversion.
type Code string

// Scan accepts the representation returned by the SQL driver.
func (c *Code) Scan(value any) error {
	switch value := value.(type) {
	case string:
		*c = Code(value)
	case []byte:
		*c = Code(value)
	default:
		return fmt.Errorf("unexpected code %T", value)
	}
	return nil
}

// Value preserves the database representation used before query generation.
func (c Code) Value() (driver.Value, error) { return string(c), nil }

// Owner retains its existing key spelling and JSON graph.
type Owner struct {
	Name    string         `db:"name" json:"name"`
	Id      int64          `db:"owner_key" json:"id"`
	Records []*Record      `db:"-" json:"records"`
	Audits  []Audit        `json:"audits"`
	Tags    []*Tag         `json:"tags"`
	Ignored map[string]any `db:"-" json:"ignored"`
}

// TableName preserves the application's existing table name.
func (Owner) TableName() string { return "existing_owners" }

// Relationships retains the application's graph without an external mapping file.
func (m Owner) Relationships(r orm.Relations) {
	r.HasMany(Record{}.OwnerId, m.Records)
	r.HasMany(Audit{}.OwnerId, m.Audits)
	r.ManyToMany(Tag{}, Assignment{}.OwnerId, Assignment{}.TagId, m.Tags)
}

// Record retains nullable scalar values and its existing pointer navigation.
//
//orm:columns
type Record struct {
	Id        int64          `db:"record_key" json:"id"`
	OwnerId   sql.NullInt64  `db:"owner_ref" json:"owner_id"`
	Label     sql.NullString `db:"record_label" json:"label"`
	Code      Code           `db:"code" json:"code"`
	OwnerName string         `db:"owner_name" json:"owner_name,omitempty"` //orm:column -
	Creator   *Owner         `db:"-" json:"owner"`
}

// TableName preserves the application's existing table name.
func (Record) TableName() string { return "existing_records" }

// Relationships agrees with the owner declaration on the same graph edge.
func (m Record) Relationships(r orm.Relations) { r.BelongsTo(Owner{}, m.OwnerId, m.Creator) }

// Audit preserves narrower integer references used by older application models.
type Audit struct {
	Id      int64  `db:"id" json:"id"`
	OwnerId int32  `db:"owner_ref" json:"owner_id"`
	Owner   *Owner `json:"owner"`
}

// TableName preserves the application's existing table name.
func (Audit) TableName() string { return "existing_audits" }

// Tag retains pointer graph destinations across membership loads.
type Tag struct {
	Name string `db:"name" json:"name"`
	Id   int64  `db:"id" json:"id"`
}

// TableName preserves the application's existing table name.
func (Tag) TableName() string { return "existing_tags" }

// Assignment preserves the application's composite pivot identity and integer representations.
type Assignment struct {
	OwnerId int `db:"owner_ref,key" json:"owner_id"`
	TagId   int `db:"tag_ref,key" json:"tag_id"`
}

// TableName preserves the application's existing table name.
func (Assignment) TableName() string { return "existing_assignments" }

// Assigned retains a catalog-defined caller-assigned integer identity.
type Assigned struct {
	Key  int    `db:"assigned_key" json:"id"`
	Name string `db:"name" json:"name"`
}

// TableName preserves the application's existing table name.
func (Assigned) TableName() string { return "existing_assigned" }
