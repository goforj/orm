package native

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// TestRoundTrip checks that literal defaults and generated identities do not overwrite each other.
func TestRoundTrip(t *testing.T) {
	ctx := t.Context()
	driver := os.Getenv("ORM_TEST_DRIVER")
	dialect := orm.Dialect(driver)
	dsn := os.Getenv("ORM_KEY_SQLITE")
	switch driver {
	case "sqlite":
		driver = sqlite.DriverName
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
	entries := db.Query[Entry]()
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
	if got, err := db.Query[Owner]().ByID(ctx, 42); err != nil || got.ID != owner.ID || got.Name != owner.Name {
		t.Fatal(got, err)
	}
	if _, err := orm.InsertRelated(ctx, owner.Query(db), owner.ID, owner.WithEntries(), Entry{Message: "other"}); err == nil {
		t.Fatal("keyless readback")
	}
	if _, err := owner.Query(db).With(owner.WithEntries().Limit(1)).All(ctx); err == nil {
		t.Fatal("unordered keyless limit")
	}
	if err := entries.InsertMany(ctx, []Entry{{Message: "alpha", Source: &owner.ID}, {Message: "beta", Source: &owner.ID}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := owner.Query(db).With(owner.WithEntries(Entry{}.WithOwner()).OrderByDesc("message").Limit(1)).ByID(ctx, owner.ID)
	if err != nil || len(loaded.Entries) != 1 || loaded.Entries[0].Message != "beta" || loaded.Entries[0].Owner == nil || loaded.Entries[0].Owner.ID != owner.ID {
		t.Fatal(loaded, err)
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
