package catalog

import "goforj.dev/orm"

// Document exercises ordinary, compressed, encrypted and combined storage.
//
//orm:columns
type Document struct {
	ID     int64
	Slug   string
	Notes  *string
	Secret string
	Body   []byte
}

// TableName identifies the source table.
func (Document) TableName() string { return "documents" }

// Fields leaves the lookup key readable while protecting document contents.
func (m Document) Fields(f orm.Fields) {
	f.Field(m.Notes).Compress()
	f.Field(m.Secret).Encrypt()
	f.Field(m.Body).Compress().Encrypt()
}
