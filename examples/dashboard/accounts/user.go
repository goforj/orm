// Package accounts owns the users who can appear on a dashboard.
package accounts

// User identifies a dashboard owner.
type User struct {
	ID   int64
	Name string
}

// TableName identifies the table mapped by ormgen.
func (User) TableName() string { return "users" }
