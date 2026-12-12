package catalog

// Membership uses both endpoints as the key.
type Membership struct {
	AccountID int64
	TagID     string
}

// TableName identifies the join table.
func (Membership) TableName() string { return "memberships" }
