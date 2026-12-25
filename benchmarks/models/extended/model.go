// Package main measures SQLite client workloads with correctness checks outside timing.
package main

import "goforj.dev/orm"

// node is the common fixture and batch input used by every client.
type node struct {
	ID       int64  `json:"-"`
	Name     string `json:"name"`
	ParentID int64  `json:"parent_id"`
	Status   string `json:"status"`
	Children []node `json:"-"`
	Targets  []node `json:"-"`
}

var mapping = orm.Model[node]{
	Name: "nodes", Columns: []string{"id", "name", "parent_id", "status"},
	ID:     func(n *node) *int64 { return &n.ID },
	Bind:   func(n *node, d []any) { d[0] = &n.ID; d[1] = &n.Name; d[2] = &n.ParentID; d[3] = &n.Status },
	Values: func(n *node, d []any) { d[0] = n.Name; d[1] = n.ParentID; d[2] = n.Status },
}
var idColumn = orm.BindNumberColumn[node, int64](&mapping, 0)
var parentColumn = orm.BindNumberColumn[node, int64](&mapping, 2)
var statusColumn = orm.BindTextColumn[node, string](&mapping, 3)
var children = orm.Related(
	&mapping, "parent_id",
	func(n *node) *int64 { return &n.ID },
	func(n *node) *int64 { return &n.ParentID },
	func(n *node, v []node) { n.Children = v },
).Named("Children")

// projection keeps the materialized shape identical across projection clients.
type projection struct {
	ID   int64
	Name string
}

// link maps the persisted pivot without copying either endpoint into a link row.
type link struct {
	ID       int64
	SourceID int64
	TargetID int64
}

var links = orm.Model[link]{
	Name:    "links",
	Columns: []string{"id", "source_id", "target_id"},
	ID:      func(l *link) *int64 { return &l.ID },
	Bind: func(l *link, d []any) {
		d[0], d[1], d[2] = &l.ID, &l.SourceID, &l.TargetID
	},
	Values: func(l *link, d []any) { d[0], d[1] = l.SourceID, l.TargetID },
}

var targets = orm.Through(
	&links, &mapping,
	"source_id", "target_id", "id",
	func(n *node) int64 { return n.ID },
	func(l *link) int64 { return l.SourceID },
	func(l *link) int64 { return l.TargetID },
	func(n *node) int64 { return n.ID },
	func(n *node, values []node) { n.Targets = values },
).Named("Targets")
