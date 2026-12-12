package dashboard

// Note records an observation about a monitor or check.
type Note struct {
	ID        int64
	OwnerID   int64
	OwnerKind string
	Body      string
	//orm:begin relationships
	Check   *Check
	Monitor *Monitor
	//orm:end relationships
}

// TableName identifies the table used for check notes.
func (Note) TableName() string { return "notes" }
