// Package catalog exercises model generation with both inferred and declared relationships.
package catalog

import "github.com/goforj/orm/native"

// Account records a tenant's versioned resource.
type Account struct {
	ID        int64
	TenantID  int64
	Name      string
	Version   int64
	DeletedAt native.DeletedAt
	//orm:begin relationships
	Profile *Profile
	Tags    []Tag
	//orm:end relationships
}

// TableName identifies the source table.
func (Account) TableName() string { return "accounts" }

// Relationships declares the join independently of database constraints.
func (Account) Relationships(r native.Relationships) {
	r.ManyToMany(Tag{}, Membership{}.AccountID, Membership{}.TagID)
}

// AccountNameUpdate preserves an explicitly supplied empty name.
type AccountNameUpdate struct{ Name string }
