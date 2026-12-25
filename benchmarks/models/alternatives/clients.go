// Package main compares SQLite read APIs on the shared blog fixture.
package main

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jmoiron/sqlx"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/bob/dialect/sqlite"
	"github.com/stephenafamo/bob/dialect/sqlite/sm"
	"github.com/stephenafamo/scan"
	"goforj.dev/orm"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
)

// post preserves every scalar column for full-row comparisons.
type post struct {
	ID        int64  `db:"id" xorm:"'id' pk"`
	Title     string `db:"title"`
	Published bool   `db:"published"`
	Category  string `db:"category"`
	BlogID    int64  `db:"blog_id" xorm:"'blog_id'"`
}

// projection materializes only the two requested columns.
type projection struct {
	ID    int64  `db:"id" xorm:"'id'"`
	Title string `db:"title"`
}

var mapping = orm.Model[post]{
	Name: "posts", Columns: []string{"id", "title", "published", "category", "blog_id"},
	ID: func(p *post) *int64 { return &p.ID },
	Bind: func(p *post, d []any) {
		d[0] = &p.ID
		d[1] = &p.Title
		d[2] = &p.Published
		d[3] = &p.Category
		d[4] = &p.BlogID
	},
	Values: func(p *post, d []any) { d[0] = p.Title; d[1] = p.Published; d[2] = p.Category; d[3] = p.BlogID },
}
var idColumn = orm.BindNumberColumn[post, int64](&mapping, 0)
var publishedColumn = orm.BindColumn[post, bool](&mapping, 2)

// client binds each library to the same single-connection fixture pool.
type client struct {
	name string
	pool *sql.DB
	sqlx *sqlx.DB
	bob  bob.DB
	orm  orm.DB
	xorm *xorm.Engine
}

// newClient prepares wrappers outside the measured operation.
func newClient(name string, pool *sql.DB) (client, error) {
	c := client{name: name, pool: pool}
	switch name {
	case "sql":
	case "sqlx":
		c.sqlx = sqlx.NewDb(pool, "sqlite3")
	case "bob":
		c.bob = bob.NewDB(pool)
	case "orm":
		c.orm = orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	case "xorm":
		var err error
		c.xorm, err = xorm.NewEngineWithDB("sqlite3", ":memory:", core.FromDB(pool))
		if err != nil {
			return c, err
		}
	default:
		return c, fmt.Errorf("unknown client %q", name)
	}
	return c, nil
}

// find executes a complete primary-key query with no prepared-statement cache.
func (c client) find(ctx context.Context, id int64) (post, error) {
	var p post
	switch c.name {
	case "orm":
		return mapping.Query(c.orm).ByID(ctx, id)
	case "sqlx":
		err := c.sqlx.GetContext(ctx, &p, "SELECT id,title,published,category,blog_id FROM posts WHERE id=?", id)
		return p, err
	case "bob":
		q := sqlite.Select(
			sm.Columns("id", "title", "published", "category", "blog_id"),
			sm.From("posts"),
			sm.Where(sqlite.Quote("id").EQ(sqlite.Arg(id))),
		)
		return bob.One(ctx, c.bob, q, scan.StructMapper[post]())
	case "xorm":
		found, err := c.xorm.Context(ctx).Table("posts").ID(id).Get(&p)
		if err == nil && !found {
			err = sql.ErrNoRows
		}
		return p, err
	}
	err := c.pool.QueryRowContext(ctx, "SELECT id,title,published,category,blog_id FROM posts WHERE id=?", id).Scan(&p.ID, &p.Title, &p.Published, &p.Category, &p.BlogID)
	return p, err
}

// list selects twenty ordered published posts using the same lower bound.
func (c client) list(ctx context.Context, id int64) ([]post, error) {
	var out []post
	switch c.name {
	case "orm":
		return mapping.Query(c.orm).
			Filter(
				publishedColumn.Eq(true),
				idColumn.Gte(id),
			).
			Sort(idColumn.Asc()).
			Limit(20).
			All(ctx)
	case "sqlx":
		err := c.sqlx.SelectContext(ctx, &out, "SELECT id,title,published,category,blog_id FROM posts WHERE published=? AND id>=? ORDER BY id LIMIT 20", true, id)
		return out, err
	case "bob":
		q := sqlite.Select(
			sm.Columns("id", "title", "published", "category", "blog_id"),
			sm.From("posts"),
			sm.Where(sqlite.Quote("published").EQ(sqlite.Arg(true))),
			sm.Where(sqlite.Quote("id").GTE(sqlite.Arg(id))),
			sm.OrderBy("id"), sm.Limit(20),
		)
		return bob.All(ctx, c.bob, q, scan.StructMapper[post]())
	case "xorm":
		err := c.xorm.Context(ctx).
			Table("posts").
			Where("published = ? AND id >= ?", true, id).
			Asc("id").
			Limit(20).
			Find(&out)
		return out, err
	}
	rows, err := c.pool.QueryContext(ctx, "SELECT id,title,published,category,blog_id FROM posts WHERE published=? AND id>=? ORDER BY id LIMIT 20", true, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p post
		if err = rows.Scan(&p.ID, &p.Title, &p.Published, &p.Category, &p.BlogID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// project uses the same page predicate but selects only id and title.
func (c client) project(ctx context.Context, id int64) ([]projection, error) {
	var out []projection
	switch c.name {
	case "orm":
		return orm.ProjectWith[projection](ctx, mapping.Query(c.orm).
			Filter(
				publishedColumn.Eq(true),
				idColumn.Gte(id),
			).
			Sort(idColumn.Asc()).
			Limit(20))
	case "sqlx":
		err := c.sqlx.SelectContext(ctx, &out, "SELECT id,title FROM posts WHERE published=? AND id>=? ORDER BY id LIMIT 20", true, id)
		return out, err
	case "bob":
		q := sqlite.Select(
			sm.Columns("id", "title"),
			sm.From("posts"),
			sm.Where(sqlite.Quote("published").EQ(sqlite.Arg(true))),
			sm.Where(sqlite.Quote("id").GTE(sqlite.Arg(id))),
			sm.OrderBy("id"), sm.Limit(20),
		)
		return bob.All(ctx, c.bob, q, scan.StructMapper[projection]())
	case "xorm":
		err := c.xorm.Context(ctx).
			Table("posts").
			Cols("id", "title").
			Where("published = ? AND id >= ?", true, id).
			Asc("id").
			Limit(20).
			Find(&out)
		return out, err
	}
	rows, err := c.pool.QueryContext(ctx, "SELECT id,title FROM posts WHERE published=? AND id>=? ORDER BY id LIMIT 20", true, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p projection
		if err = rows.Scan(&p.ID, &p.Title); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
