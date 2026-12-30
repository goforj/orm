// Package models shares one account mapping between Go filters and handwritten SQL.
package models

import "goforj.dev/orm"

// Account is the same record used by the fluent builder and the SQL join.
//
//orm:columns
type Account struct {
	ID        int64
	TenantID  int64
	Name      string
	Version   int64
	DeletedAt orm.DeletedAt
}

// TableName binds Account to its existing table.
func (Account) TableName() string { return "accounts" }
