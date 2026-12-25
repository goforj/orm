package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Comment maps the existing discussion fixture.
type Comment struct{ ent.Schema }

// Fields preserves the explicit post_id needed for relationship assertions.
func (Comment) Fields() []ent.Field {
	return []ent.Field{field.Int64("id"), field.Int64("post_id"), field.String("body")}
}

// Edges binds eager loading to the fixture's post_id column.
func (Comment) Edges() []ent.Edge {
	return []ent.Edge{edge.From("post", Post.Type).Ref("comments").Field("post_id").Unique().Required()}
}
