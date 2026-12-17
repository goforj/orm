package catalog

// Tag has an application-assigned string key.
//
//orm:columns
type Tag struct {
	ID       string
	TenantID int64
	Label    string
}

// TableName identifies the source table.
func (Tag) TableName() string { return "tags" }
