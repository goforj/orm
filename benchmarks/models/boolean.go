package main

import (
	"context"
	"database/sql"

	"goforj.dev/orm"
	"goforj.dev/orm/benchmarks/models/blog"
)

// fixedBooleanCount keeps predicate construction inside the normal timing boundary.
func fixedBooleanCount(client string, pool *sql.DB) run {
	if client == "orm-fixed" {
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		ctx := context.Background()
		return func(op string, _ int64, _ bool) int64 {
			if op != "count" {
				panic(op)
			}
			q := db.Query[blog.Post]()
			p := blog.Posts()
			return must(q.Filter(orm.IsTrue(p.Published)).Count(ctx))
		}
	}
	query := "SELECT COUNT(*) FROM posts WHERE published = 1"
	if pg {
		query = "SELECT COUNT(*) FROM posts WHERE published = TRUE"
	}
	return func(op string, _ int64, _ bool) int64 {
		if op != "count" {
			panic(op)
		}
		var count int64
		if err := pool.QueryRow(query).Scan(&count); err != nil {
			panic(err)
		}
		return count
	}
}
