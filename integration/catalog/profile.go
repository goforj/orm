package catalog

// Profile has an optional unique parent inferred from the database.
//
//orm:columns
type Profile struct {
	ID          int64
	AccountID   *int64
	TenantID    int64
	Description *string
	//orm:begin relationships
	Account *Account
	//orm:end relationships
}

// TableName identifies the source table.
func (Profile) TableName() string { return "profiles" }
