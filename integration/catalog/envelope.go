package catalog

import (
	"encoding/xml"

	"goforj.dev/orm"
)

// Preferences is a value object shared by the JSON and XML fields.
type Preferences struct {
	Theme  string
	Alerts bool
}

// Envelope combines native JSON with transformed and custom payloads.
//
//orm:columns
type Envelope struct {
	ID       int64
	Slug     string
	Settings Preferences
	Metadata map[string]string
	Labels   []string
	Backup   *Preferences
}

// TableName identifies the mapped table.
func (Envelope) TableName() string { return "envelopes" }

// Fields keeps metadata private and preserves the legacy XML backup format.
func (m Envelope) Fields(f orm.Fields) {
	f.Field(m.Settings).JSON()
	f.Field(m.Metadata).JSON().Compress().Encrypt()
	f.Field(m.Labels).JSON()
	f.Field(m.Backup).Codec(xmlCodec).Compress()
}

var xmlCodec xmlFormat

type xmlFormat struct{}

// Marshal preserves the XML representation used by existing backups.
func (xmlFormat) Marshal(v any) ([]byte, error) { return xml.Marshal(v) }

// Unmarshal restores the application value from a backup.
func (xmlFormat) Unmarshal(data []byte, v any) error { return xml.Unmarshal(data, v) }
