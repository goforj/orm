package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Post maps the fixture without adding timestamps or mutation hooks.
type Post struct{ ent.Schema }

// Fields exposes blog_id directly so inserts remain single statements.
func (Post) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"), field.String("title"), field.Bool("published"),
		field.String("category"), field.Int64("blog_id"),
	}
}

// Edges binds both levels of eager loading to existing foreign-key columns.
func (Post) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blog", Blog.Type).Ref("posts").Field("blog_id").Unique().Required(),
		edge.To("comments", Comment.Type),
	}
}
