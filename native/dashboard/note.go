package dashboard

import "github.com/goforj/orm/native"

// Note has two possible parent types sharing the same key space.
type Note struct {
	ID, OwnerID     int64
	OwnerKind, Body string
	Check           *Check
	Monitor         *Monitor
}

var notes = native.Model[Note]{
	Name: "notes", Columns: []string{"id", "owner_id", "owner_kind", "body"},
	ID:     func(n *Note) *int64 { return &n.ID },
	Bind:   func(n *Note, a []any) { a[0], a[1], a[2], a[3] = &n.ID, &n.OwnerID, &n.OwnerKind, &n.Body },
	Values: func(n *Note, a []any) { a[0], a[1], a[2] = n.OwnerID, n.OwnerKind, n.Body },
}
