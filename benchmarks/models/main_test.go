package main

import (
	"fmt"
	"os"
	"testing"

	"goforj.dev/orm/benchmarks/models/blog"
)

// TestModelOperations checks the Go clients without Docker or timing thresholds.
func TestModelOperations(t *testing.T) {
	fixture := string(must(os.ReadFile("fixture.sql")))
	const unchanged = "2000/2001000/0/0/0"
	cases := []struct {
		op    string
		sum   int64
		state string
	}{
		{"find", 15, unchanged},
		{"list", 207, unchanged},
		{"related", 217, unchanged},
		{"nested", 125, unchanged},
		{"count", 5000, unchanged},
		{"insert", 10015, "2005/2011015/0/0/5"},
		{"update", 5, "2000/2001000/5/15/0"},
		{"delete", 5, "1995/2000985/0/0/0"},
		{"mixed", 11, "2000/2001000/1/5/0"},
	}
	for _, client := range []string{"raw", "orm", "gorm", "laravel", "bun", "ent"} {
		for _, tc := range cases {
			t.Run(client+"/"+tc.op, func(t *testing.T) {
				got := sample(client, tc.op, 5, fixture, dsn, nil)
				if got["allocs"].(uint64) == 0 || got["bytes"].(uint64) == 0 {
					t.Fatalf("missing allocation measurements: %v", got)
				}
				if got["sum"] != tc.sum || got["state"] != tc.state {
					t.Fatalf("got %v, want checksum %d and state %s", got, tc.sum, tc.state)
				}
			})
		}
	}
}

// TestVerifyPage rejects partial hydration even when the final record looks correct.
func TestVerifyPage(t *testing.T) {
	for _, name := range []string{"short", "parent", "child", "missing", "unexpected"} {
		t.Run(name, func(t *testing.T) {
			page := make([]blog.Post, 20)
			for i := range page {
				id := int64(2*i + 1)
				page[i] = blog.Post{
					ID:        id,
					Title:     fmt.Sprintf("Post %d", id),
					Published: true,
					Category:  "news", BlogID: (id-1)/20 + 1,
					Comments: []blog.Comment{{ID: 2*id - 1, PostID: id, Body: "First!"}, {ID: 2 * id, PostID: id, Body: "Thanks!"}},
				}
			}
			verifyPage(page, true)
			switch name {
			case "short":
				page = page[:19]
			case "parent":
				page[2].Published = false
			case "child":
				page[4].Comments[0].PostID = 1
			case "missing":
				page[8].Comments = nil
			}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted incorrect page")
				}
			}()
			verifyPage(page, name != "unexpected")
		})
	}
}

// TestBlogResult rejects a truncated archive or a duplicate post replacing a missing one.
func TestBlogResult(t *testing.T) {
	for _, name := range []string{"short", "duplicate", "outside"} {
		t.Run(name, func(t *testing.T) {
			b := blog.Blog{ID: 1, Name: "Blog 1", Posts: make([]blog.Post, 20)}
			for i := range b.Posts {
				id := int64(i + 1)
				b.Posts[i] = blog.Post{
					ID: id, Title: fmt.Sprintf("Post %d", id), BlogID: 1,
					Category: "news", Published: id%2 == 1,
					Comments: []blog.Comment{
						{ID: 2*id - 1, PostID: id, Body: "First!"},
						{ID: 2 * id, PostID: id, Body: "Thanks!"},
					},
				}
			}
			blogResult(b, true)
			switch name {
			case "short":
				b.Posts = b.Posts[:19]
			case "duplicate":
				b.Posts[8] = b.Posts[2]
			case "outside":
				b.Posts[8].ID = 21
			}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted incorrect archive")
				}
			}()
			blogResult(b, true)
		})
	}
}
