// Package main compares six Go clients on identical blog fixtures.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/benchmarks/models/blog"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type run func(string, int64, bool) int64

var (
	engine                 = os.Getenv("MODEL_ENGINE")
	pg                     = engine == "postgres"
	dialect                = orm.SQLite
	driverName, dsn        = "sqlite3", ":memory:"
	fixtureFile, stateFile = "fixture.sql", "state.sql"
)

// must aborts a sample on the first failed statement.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// result requires a successful write before counting the affected rows.
func result(r *gorm.DB) int64 {
	if r.Error != nil {
		panic(r.Error)
	}
	return r.RowsAffected
}

// native keeps query construction inside the timed operation.
func native(pool *sql.DB) run {
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	ctx := context.Background()
	return func(op string, id int64, verify bool) int64 {
		if op == "nested" {
			b := must(db.Query[blog.Blog]().
				WithPosts(blog.Post{}.WithComments()).
				ByID(ctx, (id-1)%100+1))
			return blogResult(b, verify)
		}
		q := db.Query[blog.Post]()
		p := blog.Posts()
		switch op {
		case "find":
			row := must(q.ByID(ctx, id))
			return row.ID
		case "list", "related":
			q = q.Filter(
				p.Published.Eq(true),
				p.ID.Gte(id),
			).Sort(p.ID.Asc()).Limit(20)
			if op == "related" {
				q = q.WithComments()
			}
			rows := must(q.All(ctx))
			if verify {
				verifyPage(rows, op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Comments))
		case "count":
			return must(q.Filter(p.Published.Eq(true)).Count(ctx))
		case "insert":
			row := blog.Post{Title: fmt.Sprintf("New post %d", id), Published: true, Category: "news", BlogID: 1}
			if err := q.Insert(ctx, &row); err != nil {
				panic(err)
			}
			return row.ID
		case "update":
			return must(q.WhereID(id).Update(ctx, p.Category.Set("tech")))
		case "delete":
			return must(q.WhereID(id).Delete(ctx))
		}
		panic(op)
	}
}

// gormClient disables the extra transaction wrapper so every mutation autocommits once.
func gormClient(pool *sql.DB) run {
	var driver gorm.Dialector = sqlite.Dialector{Conn: pool}
	if pg {
		driver = postgres.New(postgres.Config{Conn: pool})
	} else if dialect == orm.MySQL {
		driver = mysql.New(mysql.Config{Conn: pool})
	}
	db := must(gorm.Open(driver, &gorm.Config{
		SkipDefaultTransaction: true,
		// Keep slow-query diagnostics out of the machine-readable results.
		Logger: logger.Discard,
	}))
	return func(op string, id int64, verify bool) int64 {
		switch op {
		case "nested":
			var b blog.Blog
			result(db.Preload("Posts.Comments").First(&b, (id-1)%100+1))
			return blogResult(b, verify)
		case "find":
			var row blog.Post
			result(db.First(&row, id))
			return row.ID
		case "list", "related":
			var rows []blog.Post
			q := db.Where("published = ? AND id >= ?", true, id).
				Order("id").
				Limit(20)
			if op == "related" {
				q = q.Preload("Comments")
			}
			result(q.Find(&rows))
			if verify {
				verifyPage(rows, op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Comments))
		case "count":
			var count int64
			result(db.Model(&blog.Post{}).Where("published = ?", true).Count(&count))
			return count
		case "insert":
			row := blog.Post{Title: fmt.Sprintf("New post %d", id), Published: true, Category: "news", BlogID: 1}
			result(db.Create(&row))
			return row.ID
		case "update":
			return result(db.Model(&blog.Post{}).Where("id = ?", id).Update("category", "tech"))
		case "delete":
			return result(db.Delete(&blog.Post{}, id))
		}
		panic(op)
	}
}

// raw uses hand-written SQL and assembles the relationship with one extra query.
func raw(db *sql.DB) run {
	findBlog := "SELECT * FROM blogs WHERE id = ?"
	postsForBlog := "SELECT * FROM posts WHERE blog_id = ?"
	find := "SELECT * FROM posts WHERE id = ?"
	list := "SELECT * FROM posts WHERE published = ? AND id >= ? ORDER BY id LIMIT 20"
	count := "SELECT COUNT(*) FROM posts WHERE published = ?"
	update := "UPDATE posts SET category = ? WHERE id = ?"
	remove := "DELETE FROM posts WHERE id = ?"
	childrenSQL := "SELECT * FROM comments WHERE post_id IN (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
	if pg {
		findBlog = "SELECT * FROM blogs WHERE id = $1"
		postsForBlog = "SELECT * FROM posts WHERE blog_id = $1"
		find = "SELECT * FROM posts WHERE id = $1"
		list = "SELECT * FROM posts WHERE published = $1 AND id >= $2 ORDER BY id LIMIT 20"
		count = "SELECT COUNT(*) FROM posts WHERE published = $1"
		update = "UPDATE posts SET category = $1 WHERE id = $2"
		remove = "DELETE FROM posts WHERE id = $1"
		childrenSQL = "SELECT * FROM comments WHERE post_id IN ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)"
	}
	return func(op string, id int64, verify bool) int64 {
		switch op {
		case "find":
			var m blog.Post
			if err := db.QueryRow(find, id).Scan(&m.ID, &m.Title, &m.Published, &m.Category, &m.BlogID); err != nil {
				panic(err)
			}
			return m.ID
		case "list", "related", "nested":
			var b blog.Blog
			var rs *sql.Rows
			if op == "nested" {
				if err := db.QueryRow(findBlog, (id-1)%100+1).Scan(&b.ID, &b.Name); err != nil {
					panic(err)
				}
				rs = must(db.Query(postsForBlog, b.ID))
			} else {
				rs = must(db.Query(list, true, id))
			}
			rows := make([]blog.Post, 0, 20)
			for rs.Next() {
				var m blog.Post
				if err := rs.Scan(&m.ID, &m.Title, &m.Published, &m.Category, &m.BlogID); err != nil {
					panic(err)
				}
				rows = append(rows, m)
			}
			if err := rs.Err(); err != nil {
				panic(err)
			}
			if op != "list" {
				parents := map[int64]*blog.Post{}
				ids := make([]any, len(rows))
				for i := range rows {
					ids[i] = rows[i].ID
					parents[rows[i].ID] = &rows[i]
				}
				children := must(db.Query(childrenSQL, ids...))
				for children.Next() {
					var c blog.Comment
					if err := children.Scan(&c.ID, &c.PostID, &c.Body); err != nil {
						panic(err)
					}
					parent := parents[c.PostID]
					parent.Comments = append(parent.Comments, c)
				}
				if err := children.Err(); err != nil {
					panic(err)
				}
			}
			if op == "nested" {
				b.Posts = rows
				return blogResult(b, verify)
			}
			if verify {
				verifyPage(rows, op == "related")
			}
			return rows[19].ID + int64(len(rows[19].Comments))
		case "count":
			var n int64
			if err := db.QueryRow(count, true).Scan(&n); err != nil {
				panic(err)
			}
			return n
		case "insert":
			if pg {
				var key int64
				if err := db.QueryRow("INSERT INTO posts(title,published,category,blog_id) VALUES ($1,$2,$3,$4) RETURNING id", fmt.Sprintf("New post %d", id), true, "news", 1).Scan(&key); err != nil {
					panic(err)
				}
				return key
			}
			return must(must(db.Exec("INSERT INTO posts(title,published,category,blog_id) VALUES (?,?,?,?)", fmt.Sprintf("New post %d", id), true, "news", 1)).LastInsertId())
		case "update":
			return must(must(db.Exec(update, "tech", id)).RowsAffected())
		case "delete":
			return must(must(db.Exec(remove, id)).RowsAffected())
		}
		panic(op)
	}
}

// mixed uses the same point reads and committed updates as the individual workloads.
func mixed(fn run) run {
	return func(_ string, id int64, verify bool) int64 {
		if id%5 == 0 {
			return fn("update", id, verify)
		}
		return fn("find", id, verify)
	}
}

const dropTables = "DROP TABLE comments; DROP TABLE posts; DROP TABLE blogs;"

// openClient shares client setup between timing and statement verification.
func openClient(client string, db *sql.DB) (run, func()) {
	var fn run
	switch client {
	case "orm":
		fn = native(db)
	case "orm-fixed", "raw-fixed":
		fn = fixedBooleanCount(client, db)
	case "gorm":
		fn = gormClient(db)
	case "raw":
		fn = raw(db)
	case "laravel":
		runLaravel, conn := laravelClient(db)
		return runLaravel, func() { conn.Close() }
	case "bun":
		fn = bunClient(db)
	case "ent":
		fn = entClient(db)
	default:
		panic(client)
	}
	return fn, func() {}
}

// sample times only active operations, keeping warmup and turn handoffs outside the clock.
func sample(client, op string, n int, fixture, source string, yield func()) map[string]any {
	db := must(sql.Open(driverName, source))
	defer db.Close()
	db.SetMaxOpenConns(1)
	must(db.Exec(fixture))
	fn, closeClient := openClient(client, db)
	defer closeClient()
	if op == "mixed" {
		fn = mixed(fn)
	}
	// Reset writes after warming the statements and model metadata.
	for i := int64(1); i <= 32; i++ {
		fn(op, i, i == 1)
	}
	must(db.Exec(dropTables + fixture))
	var sum, elapsed int64
	step := n
	if yield != nil {
		step = turnSize
		yield()
	}
	// Read process counters outside the timer, as in Go's benchmark runner.
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for offset := 0; offset < n; offset += step {
		if offset > 0 {
			yield()
		}
		end := int64(min(offset+step, n))
		start := time.Now()
		for i := int64(offset + 1); i <= end; i++ {
			sum += fn(op, i, false)
		}
		elapsed += time.Since(start).Nanoseconds()
	}
	runtime.ReadMemStats(&after)
	if yield != nil {
		yield()
	}
	var state, engine string
	if err := db.QueryRow(strings.TrimSpace(string(must(os.ReadFile(stateFile))))).Scan(&state, &engine); err != nil {
		panic(err)
	}
	must(db.Exec(dropTables))
	return map[string]any{
		"ns":     elapsed,
		"allocs": after.Mallocs - before.Mallocs,
		"bytes":  after.TotalAlloc - before.TotalAlloc,
		"sum":    sum,
		"state":  state,
		"engine": engine,
	}
}

// main emits one JSON object per client round for the shared verifier.
func main() {
	switch engine {
	case "", "sqlite":
		driverName = must(sqliteDriverName(os.Getenv("MODEL_SQLITE_DRIVER")))
	case "postgres":
		dialect = orm.Postgres
		driverName, dsn = "pgx", "postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable"
		fixtureFile, stateFile = "postgres.sql", "postgres-state.sql"
	case "mysql", "mariadb":
		dialect = orm.MySQL
		driverName, dsn = "mysql", "models:models@tcp(127.0.0.1:3306)/models?multiStatements=true"
		fixtureFile, stateFile = "mysql.sql", "mysql-state.sql"
	default:
		panic("unknown benchmark engine: " + engine)
	}
	client := os.Args[1]
	if client == "turns" {
		must(os.Stdout.Write(runTurns(os.Args[2], must(strconv.Atoi(os.Args[3])), os.Args[4], os.Args[5:])))
		return
	}
	if client == "slot" {
		runSlot(os.Args[2:])
		return
	}
	if client == "version" {
		if err := json.NewEncoder(os.Stdout).Encode(workerVersion()); err != nil {
			panic(err)
		}
		return
	}
	fixture := string(must(os.ReadFile(fixtureFile)))
	if client == "trace" {
		if err := json.NewEncoder(os.Stdout).Encode(traceClient(os.Args[2], fixture, os.Args[3:])); err != nil {
			panic(err)
		}
		return
	}
	n := must(strconv.Atoi(os.Args[2]))
	out := map[string]any{}
	for _, op := range os.Args[3:] {
		out[op] = sample(client, op, n, fixture, dsn, nil)
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		panic(err)
	}
}

// blogResult checks the full first blog outside the timed loop, independent of post order.
func blogResult(b blog.Blog, verify bool) int64 {
	if verify {
		if b.ID != 1 || b.Name != "Blog 1" || len(b.Posts) != 20 {
			panic("unexpected blog")
		}
		seen := map[int64]bool{}
		for _, post := range b.Posts {
			if post.ID < 1 || post.ID > 20 || seen[post.ID] {
				panic("unexpected post in blog")
			}
			seen[post.ID] = true
			verifyPost(post, post.ID, true)
		}
	}
	return b.ID + int64(len(b.Posts)+len(b.Posts[0].Comments))
}

// verifyPage checks the first ordered page before the timed pass.
func verifyPage(page []blog.Post, related bool) {
	if len(page) != 20 {
		panic("incomplete page")
	}
	for i, post := range page {
		verifyPost(post, int64(2*i+1), related)
	}
}

// verifyPost requires both comments to belong to the expected post.
func verifyPost(m blog.Post, id int64, related bool) {
	if m.ID != id || m.Title != fmt.Sprintf("Post %d", id) || m.Published != (id%2 == 1) || m.Category != "news" || m.BlogID != (id-1)/20+1 {
		panic("unexpected post")
	}
	if !related && len(m.Comments) == 0 {
		return
	}
	first, second := blog.Comment{ID: 2*id - 1, PostID: id, Body: "First!"}, blog.Comment{ID: 2 * id, PostID: id, Body: "Thanks!"}
	if !related || len(m.Comments) != 2 || !slices.Contains(m.Comments, first) || !slices.Contains(m.Comments, second) {
		panic("unexpected comments")
	}
}
