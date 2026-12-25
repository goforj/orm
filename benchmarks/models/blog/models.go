// Package blog models the publishing example used in the performance comparison.
package blog

import "goforj.dev/orm"

// Blog groups posts under a publication.
//
//orm:columns
type Blog struct {
	ID   int64
	Name string
	//orm:begin relationships
	Posts []Post
	//orm:end relationships
}

// TableName maps Blog to its fixture table.
func (Blog) TableName() string { return "blogs" }

// Relationships lets callers load a blog's posts through BlogID.
func (Blog) Relationships(r orm.Relationships) {
	r.HasMany(Post{}.BlogID)
}

// Post represents a draft or published article.
//
//orm:columns
type Post struct {
	ID        int64
	Title     string
	Published bool
	Category  string
	BlogID    int64
	//orm:begin relationships
	Comments []Comment
	Blog     *Blog
	//orm:end relationships
}

// TableName maps Post to its fixture table.
func (Post) TableName() string { return "posts" }

// Relationships lets callers load the discussion for each post.
func (Post) Relationships(r orm.Relationships) {
	r.HasMany(Comment{}.PostID)
}

// Comment belongs to a single post.
//
//orm:columns
type Comment struct {
	ID     int64
	PostID int64
	Body   string
	//orm:begin relationships
	Post *Post
	//orm:end relationships
}

// TableName maps Comment to its fixture table.
func (Comment) TableName() string { return "comments" }
