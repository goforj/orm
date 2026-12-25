package main

import (
	"database/sql"
	"os"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/benchmarks/models/blog"
)

// TestRelationshipExamples keeps the public feed and editorial archive in the README executable.
func TestRelationshipExamples(t *testing.T) {
	pool := must(sql.Open("sqlite3", ":memory:"))
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	must(pool.Exec(string(must(os.ReadFile("fixture.sql")))))
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	ctx := t.Context()

	posts, err := db.Query[blog.Post]().
		Filter(blog.Posts().Published.Eq(true)).
		Sort(blog.Posts().ID.Desc()).
		Limit(20).
		WithComments().
		All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 20 {
		t.Fatalf("got %d posts, want 20", len(posts))
	}
	for i, post := range posts {
		verifyPost(post, int64(1999-2*i), true)
	}

	blogID := int64(1)
	archive, err := db.Query[blog.Blog]().
		WithPosts(blog.Post{}.WithComments()).
		ByID(ctx, blogID)
	if err != nil {
		t.Fatal(err)
	}
	blogResult(archive, true)

	// Leave the newest published post without a comment.
	must(pool.Exec("DELETE FROM comments WHERE post_id = 1999"))

	published := db.Query[blog.Post]().Filter(blog.Posts().Published.Eq(true))
	comments := blog.Post{}.WithComments()
	withLatest, err := published.
		With(comments.Sort(blog.Comments().ID.Desc()).Limit(1)).
		Sort(blog.Posts().ID.Desc()).
		Limit(20).
		All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(withLatest) != 20 || withLatest[0].ID != 1999 || len(withLatest[0].Comments) != 0 {
		t.Fatal("the latest post should stay in the feed without comments")
	}
	for _, post := range withLatest[1:] {
		if len(post.Comments) != 1 || post.Comments[0].ID != 2*post.ID {
			t.Fatalf("post %d did not load its newest comment", post.ID)
		}
	}

	discussed, err := published.
		WhereHasAtLeast(comments, 2).
		WithComments().
		All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(discussed) != 999 || len(discussed[0].Comments) != 2 {
		t.Fatal("unexpected discussed result")
	}

	unanswered, err := published.WhereMissing(comments).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(unanswered) != 1 || unanswered[0].ID != 1999 {
		t.Fatal("unexpected unanswered result")
	}

	matching := comments.Filter(blog.Comments().Body.Like("%Thanks%"))
	threads, err := published.
		WhereHas(matching).
		WithComments().
		All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 999 || len(threads[0].Comments) != 2 {
		t.Fatal("unexpected threads result")
	}

	// Blog 1 now has comments on drafts only. Blog 2 has no published posts.
	must(pool.Exec("DELETE FROM comments WHERE post_id <= 20 AND post_id % 2 = 1"))
	must(pool.Exec("UPDATE posts SET published = false WHERE blog_id = 2"))
	activePosts := blog.Blog{}.WithPosts().
		Filter(blog.Posts().Published.Eq(true)).
		WhereHas(comments)
	blogs, err := db.Query[blog.Blog]().WhereHas(activePosts).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(blogs) != 98 {
		t.Fatalf("got %d blogs with active discussions, want 98", len(blogs))
	}
	for _, b := range blogs {
		if b.ID <= 2 || len(b.Posts) != 0 {
			t.Fatalf("unexpected blog %d with %d loaded posts", b.ID, len(b.Posts))
		}
	}
}
