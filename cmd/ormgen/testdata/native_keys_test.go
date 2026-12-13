package native

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	_ "github.com/go-sql-driver/mysql"
	"github.com/goforj/orm"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestRoundTrip checks that literal defaults and generated identities do not overwrite each other.
func TestRoundTrip(t *testing.T) {
	ctx := t.Context()
	driver := os.Getenv("ORM_TEST_DRIVER")
	dialect := orm.Dialect(driver)
	dsn := os.Getenv("ORM_KEY_SQLITE")
	switch driver {
	case "mysql":
		dsn = os.Getenv("ORM_MYSQL_DSN")
	case "postgres":
		driver = "pgx"
		dsn = os.Getenv("ORM_POSTGRES_DSN")
	}
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	entries := Entry{}.Query(db)
	if err := entries.InsertMany(ctx, []Entry{{Message: "same"}, {Message: "same"}}); err != nil {
		t.Fatal(err)
	}
	if n, err := entries.Where("message = ?", "same").Count(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if got, err := entries.OrderByDesc("message").First(ctx); err != nil || got.Source != nil || got.Message != "same" {
		t.Fatal(got, err)
	}
	article := Article{Title: "example", Body: strings.Repeat("x", 70000)}
	if err := article.Query(db).Insert(ctx, &article); err != nil || article.ID == 0 {
		t.Fatal(article.ID, err)
	}
	read, err := article.Query(db).ByID(ctx, article.ID)
	if err != nil || read.Summary != nil || read.Body != article.Body {
		t.Fatal("text round trip", err)
	}
	owner := Owner{ID: 42, Name: "assigned"}
	if err := owner.Query(db).Insert(ctx, &owner); err != nil {
		t.Fatal(err)
	}
	if got, err := owner.Query(db).ByID(ctx, 42); err != nil || got != owner {
		t.Fatal(got, err)
	}
	external := External{ID: 91, Name: "manual"}
	if err := external.Query(db).Insert(ctx, &external); err != nil {
		t.Fatal(err)
	}
	if got, err := external.Query(db).ByID(ctx, 91); err != nil || got != external {
		t.Fatal(got, err)
	}
	day := time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC)
	sample := Sample{BuildID: "alpha", SampledOn: day, Score: 8}
	if err := sample.Query(db).Insert(ctx, &sample); err != nil {
		t.Fatal(err)
	}
	got, err := sample.Query(db).ByID(ctx, SampleKey{BuildID: "alpha", SampledOn: day})
	if err != nil || !got.SampledOn.Equal(day) || got.Score != 8 {
		t.Fatal(got, err)
	}
}
