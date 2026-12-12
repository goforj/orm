package catalog

// Device keeps its display name on the legacy column.
type Device struct {
	ID      int64
	Name    string //orm:column display_name
	Active  int64
	OwnerID *int64
}

// TableName keeps the device model on its existing table.
func (Device) TableName() string { return "devices" }

// Label maps the promoted name, which another embedding shadows.
type Label struct{ Name string }

// Owner maps an explicitly nullable column.
type Owner struct{ OwnerID *int64 }

// Details lets an edit omit the owner independently.
type Details struct{ *Owner }

// Name is a group with a name that shadows Label.Name.
type Name struct {
	Active int64
	Details
}

// DeviceEditUpdate keeps the label mandatory and the rest conditional.
type DeviceEditUpdate struct {
	Label
	*Name
}
