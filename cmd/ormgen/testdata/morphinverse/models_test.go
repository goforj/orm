package morph

import (
	"database/sql"
	"os"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestInverseKinds checks that each navigation accepts only its declared discriminator value.
func TestInverseKinds(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_MORPH_INVERSE_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	ctx := t.Context()
	for _, stmt := range []string{
		"INSERT INTO posts VALUES(1),(2)",
		"INSERT INTO comments VALUES(10,1,'post'),(20,1,'mention'),(30,1,'unknown'),(40,2,'mention')",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	post, err := (Post{}).Query(db).WithComments().WithMentions().ByID(ctx, 1)
	if err != nil || len(post.Comments) != 1 || len(post.Mentions) != 1 {
		t.Fatal(post, err)
	}
	if post.Comments[0].ID != 10 || post.Mentions[0].ID != 20 {
		t.Fatal("mixed discriminator values", post)
	}
	rows, err := (Comment{}).Query(db).WithPost().WithMentionedPost().All(ctx)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		switch row.OwnerKind {
		case "post":
			if row.Post == nil || row.Post.ID != row.OwnerID || row.MentionedPost != nil {
				t.Fatal("post inverse", row)
			}
		case "mention":
			if row.Post != nil || row.MentionedPost == nil || row.MentionedPost.ID != row.OwnerID {
				t.Fatal("mention inverse", row)
			}
		default:
			if row.Post != nil || row.MentionedPost != nil {
				t.Fatal("unknown discriminator loaded an owner", row)
			}
		}
	}
}
