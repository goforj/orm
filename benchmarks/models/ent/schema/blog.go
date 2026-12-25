package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Blog maps the existing blogs fixture and its posts.
type Blog struct{ ent.Schema }

// Fields preserves the fixture's integer identifiers and name column.
func (Blog) Fields() []ent.Field {
	return []ent.Field{field.Int64("id"), field.String("name")}
}

// Edges enables eager loading through the existing blog_id column.
func (Blog) Edges() []ent.Edge {
	return []ent.Edge{edge.To("posts", Post.Type)}
}
