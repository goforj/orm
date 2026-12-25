package main

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/mysqldialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/schema"
	"goforj.dev/orm/benchmarks/models/blog"
)

// bunBlog binds nested eager loading to the shared fixture tables.
type bunBlog struct {
	bun.BaseModel `bun:"table:blogs,alias:blog"`
	ID            int64 `bun:",pk"`
	Name          string
	Posts         []bunPost `bun:"rel:has-many,join:id=blog_id"`
}

// bunPost preserves the fixture's autoincrement and relationship metadata.
type bunPost struct {
	bun.BaseModel `bun:"table:posts,alias:post"`
	ID            int64 `bun:",pk,autoincrement"`
	Title         string
	Published     bool
	Category      string
	BlogID        int64
	Comments      []bunComment `bun:"rel:has-many,join:id=post_id"`
}

// bunComment exposes the relation key for the shared assertions.
type bunComment struct {
	bun.BaseModel `bun:"table:comments,alias:comment"`
	ID            int64 `bun:",pk"`
	PostID        int64
	Body          string
}

// bunPosts normalizes Bun relations only when warmup verifies fixture contents.
func bunPosts(rows []bunPost) []blog.Post {
	out := make([]blog.Post, len(rows))
	for i, row := range rows {
		out[i] = blog.Post{ID: row.ID, Title: row.Title, Published: row.Published, Category: row.Category, BlogID: row.BlogID}
		for _, comment := range row.Comments {
			out[i].Comments = append(out[i].Comments, blog.Comment{ID: comment.ID, PostID: comment.PostID, Body: comment.Body})
		}
	}
	return out
}

// bunClient shares the fixture pool and leaves simple writes in autocommit mode.
func bunClient(pool *sql.DB) run {
	var driver schema.Dialect = sqlitedialect.New()
	if pg {
		driver = pgdialect.New()
	} else if engine == "mysql" || engine == "mariadb" {
		driver = mysqldialect.New()
	}
	db := bun.NewDB(pool, driver)
	ctx := context.Background()
	return func(op string, id int64, verify bool) int64 {
		switch op {
		case "find":
			row := bunPost{ID: id}
			if err := db.NewSelect().Model(&row).WherePK().Scan(ctx); err != nil {
				panic(err)
			}
			return row.ID
		case "list", "related":
			var rows []bunPost
			q := db.NewSelect().Model(&rows).
				Where("post.published = ? AND post.id >= ?", true, id).
				OrderExpr("post.id ASC").
				Limit(20)
			if op == "related" {
				q = q.Relation("Comments")
			}
			if err := q.Scan(ctx); err != nil {
				panic(err)
			}
			if verify {
				verifyPage(bunPosts(rows), op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Comments))
		case "nested":
			row := bunBlog{ID: (id-1)%100 + 1}
			if err := db.NewSelect().Model(&row).WherePK().Relation("Posts.Comments").Scan(ctx); err != nil {
				panic(err)
			}
			if verify {
				blogResult(blog.Blog{ID: row.ID, Name: row.Name, Posts: bunPosts(row.Posts)}, true)
			}
			return row.ID + int64(len(row.Posts)+len(row.Posts[0].Comments))
		case "count":
			return int64(must(db.NewSelect().Model((*bunPost)(nil)).Where("published = ?", true).Count(ctx)))
		case "insert":
			row := bunPost{Title: fmt.Sprintf("New post %d", id), Published: true, Category: "news", BlogID: 1}
			must(db.NewInsert().Model(&row).Exec(ctx))
			return row.ID
		case "update":
			q := db.NewUpdate().Model((*bunPost)(nil)).
				Set("category = ?", "tech").
				Where("id = ?", id)
			return must(must(q.Exec(ctx)).RowsAffected())
		case "delete":
			q := db.NewDelete().Model((*bunPost)(nil)).Where("id = ?", id)
			return must(must(q.Exec(ctx)).RowsAffected())
		}
		panic(op)
	}
}
