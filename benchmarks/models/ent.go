package main

import (
	"context"
	"database/sql"
	"fmt"

	entsql "entgo.io/ent/dialect/sql"
	"goforj.dev/orm/benchmarks/models/blog"
	"goforj.dev/orm/benchmarks/models/ent"
	entblog "goforj.dev/orm/benchmarks/models/ent/blog"
	"goforj.dev/orm/benchmarks/models/ent/post"
)

// entPosts normalizes generated entities only for warmup assertions.
func entPosts(rows []*ent.Post) []blog.Post {
	out := make([]blog.Post, len(rows))
	for i, row := range rows {
		out[i] = blog.Post{ID: row.ID, Title: row.Title, Published: row.Published, Category: row.Category, BlogID: row.BlogID}
		for _, comment := range row.Edges.Comments {
			out[i].Comments = append(out[i].Comments, blog.Comment{ID: comment.ID, PostID: comment.PostID, Body: comment.Body})
		}
	}
	return out
}

// entClient uses generated queries on the existing fixture pool without migrations.
func entClient(pool *sql.DB) run {
	driver := "sqlite3"
	if pg {
		driver = "postgres"
	} else if engine == "mysql" || engine == "mariadb" {
		driver = "mysql"
	}
	db := ent.NewClient(ent.Driver(entsql.OpenDB(driver, pool)))
	ctx := context.Background()
	return func(op string, id int64, verify bool) int64 {
		switch op {
		case "find":
			return must(db.Post.Get(ctx, id)).ID
		case "list", "related":
			q := db.Post.Query().
				Where(post.PublishedEQ(true), post.IDGTE(id)).
				Order(ent.Asc(post.FieldID)).
				Limit(20)
			if op == "related" {
				q = q.WithComments()
			}
			rows := must(q.All(ctx))
			if verify {
				verifyPage(entPosts(rows), op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Edges.Comments))
		case "nested":
			row := must(db.Blog.Query().
				Where(entblog.IDEQ((id-1)%100 + 1)).
				WithPosts(func(q *ent.PostQuery) { q.WithComments() }).
				Only(ctx))
			if verify {
				blogResult(blog.Blog{ID: row.ID, Name: row.Name, Posts: entPosts(row.Edges.Posts)}, true)
			}
			return row.ID + int64(len(row.Edges.Posts)+len(row.Edges.Posts[0].Edges.Comments))
		case "count":
			return int64(must(db.Post.Query().Where(post.PublishedEQ(true)).Count(ctx)))
		case "insert":
			row := must(db.Post.Create().
				SetTitle(fmt.Sprintf("New post %d", id)).
				SetPublished(true).
				SetCategory("news").
				SetBlogID(1).
				Save(ctx))
			return row.ID
		case "update":
			return int64(must(db.Post.Update().Where(post.IDEQ(id)).SetCategory("tech").Save(ctx)))
		case "delete":
			return int64(must(db.Post.Delete().Where(post.IDEQ(id)).Exec(ctx)))
		}
		panic(op)
	}
}
