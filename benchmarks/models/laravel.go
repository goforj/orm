package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"goforj.dev/orm/benchmarks/models/blog"
)

// poolDriver lets Laravel Go use the same driver and connection settings as the other clients.
type poolDriver struct{ pool *sql.DB }

// Schemes selects the existing fixture pool instead of opening a second database.
func (poolDriver) Schemes() []string { return []string{"fixture"} }

// Open preserves the fixture's SQL dialect for Laravel's query builder.
func (d poolDriver) Open(db.Config) (*sql.DB, db.Dialect, error) {
	switch engine {
	case "mysql":
		return d.pool, db.MySQL, nil
	case "mariadb":
		return d.pool, db.MariaDB, nil
	case "postgres":
		return d.pool, db.Postgres, nil
	}
	return d.pool, db.SQLite, nil
}

// Failure leaves errors unclassified because any failure aborts the sample.
func (poolDriver) Failure(error) db.Failure { return db.OtherFailure }

// Code omits driver-specific diagnostics from tracing.
func (poolDriver) Code(error) string { return "" }

// Blog exposes posts through Laravel Go's relationship metadata.
type Blog struct {
	ID    int64
	Name  string
	Posts []Post `model:"has_many"`
}

// Post maps the five columns selected by all four clients.
type Post struct {
	ID        int64
	Title     string
	Published bool
	Category  string
	BlogID    int64
	Comments  []Comment `model:"has_many"`
}

// Comment links a discussion entry to its post by convention.
type Comment struct {
	ID     int64
	PostID int64
	Body   string
}

// normalized converts Laravel models for the shared assertions only during warmup.
func normalized[T any](value any) T {
	var out T
	if err := json.Unmarshal(must(json.Marshal(value)), &out); err != nil {
		panic(err)
	}
	return out
}

// laravelClient uses Laravel Go's standalone model API on a context bound to the fixture.
func laravelClient(pool *sql.DB) (run, *db.DB) {
	conn := must(db.Open(db.Config{URL: "fixture:models"}, poolDriver{pool}))
	ctx := conn.Context(context.Background())
	return func(op string, id int64, verify bool) int64 {
		switch op {
		case "find":
			return must(model.Find[Post](ctx, id)).ID
		case "list", "related":
			q := model.Query[Post]().
				Where("published", "=", true).
				Where("id", ">=", id).
				OrderBy("id").
				Limit(20)
			if op == "related" {
				q = q.With("comments")
			}
			rows := must(q.Get(ctx))
			if verify {
				verifyPage(normalized[[]blog.Post](rows), op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Comments))
		case "nested":
			b := must(model.Query[Blog]().With("posts.comments").Find(ctx, (id-1)%100+1))
			if verify {
				blogResult(normalized[blog.Blog](b), true)
			}
			return b.ID + int64(len(b.Posts)+len(b.Posts[0].Comments))
		case "count":
			return int64(must(model.Query[Post]().Where("published", "=", true).Count(ctx)))
		case "insert":
			row := Post{Title: fmt.Sprintf("New post %d", id), Published: true, Category: "news", BlogID: 1}
			if err := model.Create(ctx, &row); err != nil {
				panic(err)
			}
			return row.ID
		case "update":
			return must(model.Query[Post]().Where("id", "=", id).Update(ctx, db.Values{"category": "tech"}))
		case "delete":
			return must(model.Query[Post]().Where("id", "=", id).Delete(ctx))
		}
		panic(op)
	}, conn
}
