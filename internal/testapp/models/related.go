package models

// Profile stores at most one configuration row per monitor.
type Profile struct {
	ID        int64
	MonitorID MonitorID
	Label     string
	ProfileRelations
}

// TagID identifies a shared label.
type TagID int64

// Tag can be applied to several monitors.
type Tag struct {
	ID   TagID
	Name string
	TagRelations
}

// MonitorTag represents an explicit, writable membership.
type MonitorTag struct {
	ID        int64
	MonitorID MonitorID
	TagID     TagID
}

// NoteOwner is the discriminator stored alongside a polymorphic key.
type NoteOwner string

// MonitorOwner identifies notes on a monitor.
const MonitorOwner NoteOwner = "monitor"

// CheckOwner identifies notes on a check.
const CheckOwner NoteOwner = "check"

// Note identifies its owning model by a discriminator and numeric key.
type Note struct {
	ID        int64
	OwnerKind NoteOwner
	OwnerID   int64
	Body      string
}
