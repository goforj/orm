package accounts

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// readCounter counts SQL statements issued by a single generated read.
type readCounter struct {
	logger.Interface
	count int
}

// Trace counts driver queries, including cursor reads used by the batch loader.
func (c *readCounter) Trace(ctx context.Context, start time.Time, sql func() (string, int64), err error) {
	c.count++
	c.Interface.Trace(ctx, start, sql, err)
}

// TestRoleQueries loads both sides of each named role and checks one-to-one cardinality.
func TestRoleQueries(t *testing.T) {
	var driver gorm.Dialector = sqlite.Open(":memory:")
	if os.Getenv("ORM_TEST_DRIVER") == "postgres" {
		driver = postgres.Open(os.Getenv("ORM_POSTGRES_DSN"))
	}
	db, err := gorm.Open(driver)
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		"CREATE TEMP TABLE users (id INTEGER PRIMARY KEY)",
		"CREATE TEMP TABLE follows (id " + map[string]string{"sqlite": "INTEGER PRIMARY KEY", "postgres": "BIGSERIAL PRIMARY KEY"}[driver.Name()] + ", follower_id INTEGER NOT NULL, followed_id INTEGER NOT NULL, label TEXT NOT NULL DEFAULT 'new', UNIQUE(follower_id,followed_id))",
		"INSERT INTO follows VALUES (30,1,2,'keep')",
		"CREATE TEMP TABLE tickets (id INTEGER PRIMARY KEY, created_by_id INTEGER NOT NULL, assigned_to_id INTEGER)",
		"CREATE TEMP TABLE profiles (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, reviewed_at TIMESTAMP)",
		"INSERT INTO users VALUES (1),(2)",
		"INSERT INTO tickets VALUES (10,1,2),(11,2,NULL)",
		"INSERT INTO profiles (id,user_id) VALUES (20,2)",
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	counter := &readCounter{Interface: tx.Logger}
	users, err := User{}.Query(tx.Session(&gorm.Session{Logger: counter})).WithFollowing(User{}.WithCreatedTickets()).WithCreatedTickets().WithAssignedTickets().WithProfile().All(ctx)
	if err != nil || len(users) != 2 || counter.count != 7 {
		t.Fatal(users, err, counter.count)
	}
	first, second := users[0], users[1]
	if len(first.Following) != 1 || first.Following[0].ID != 2 || len(first.Following[0].CreatedTickets) != 1 || first.Following[0].CreatedTickets[0].ID != 11 || second.Following == nil || len(second.Following) != 0 {
		t.Fatal(users)
	}
	if len(first.CreatedTickets) != 1 || first.CreatedTickets[0].ID != 10 || len(first.AssignedTickets) != 0 || first.Profile != nil ||
		len(second.CreatedTickets) != 1 || second.CreatedTickets[0].ID != 11 || len(second.AssignedTickets) != 1 || second.AssignedTickets[0].ID != 10 || second.Profile == nil || second.Profile.ID != 20 {
		t.Fatal(users)
	}
	links := first.EditFollowing(tx)
	if err := links.Attach(ctx, 2, 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := second.EditFollowing(tx).Attach(ctx, 2); err != nil {
		t.Fatal(err)
	}
	u := User{}
	// A cycle is safe to traverse to an explicit depth, even with overlapping requests.
	const depth = 5
	path := u.WithFollowing()
	for hop := 1; hop < depth; hop++ {
		path = u.WithFollowing(path)
	}
	counter.count = 0
	self, err := u.Query(tx.Session(&gorm.Session{Logger: counter})).With(u.WithFollowing(), path).ByID(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	for hop := range depth {
		if len(self.Following) != 1 || self.Following[0].ID != 2 {
			t.Fatal("cycle stopped early", hop)
		}
		self = self.Following[0]
	}
	if self.Following != nil || counter.count != 1+2*depth {
		t.Fatal("unexpected recursion or duplicate reads", counter.count)
	}
	networkRoot := u.Query(tx)
	following := u.WithFollowing(u.WithCreatedTickets().Where("id = ?", 11))
	type networkSummary struct{ ID, Following, Total int64 }
	summaries, err := orm.ProjectWith[networkSummary](ctx, networkRoot, u.WithFollowing().Count("Following"), u.WithFollowing().Sum("id", "Total"))
	if err != nil || len(summaries) != 2 || summaries[0] != (networkSummary{1, 2, 3}) || summaries[1] != (networkSummary{2, 1, 2}) {
		t.Fatal("pivot projection", summaries, err)
	}
	if totals, err := orm.RelatedSum[int64](ctx, networkRoot, u.WithFollowing(), "id"); err != nil || totals[1] != 3 || totals[2] != 2 {
		t.Fatal("pivot sum", totals, err)
	}
	if matches, err := networkRoot.WhereHas(following).All(ctx); err != nil || len(matches) != 2 {
		t.Fatal("nested following", matches, err)
	}
	if matches, err := networkRoot.WhereHasAtLeast(u.WithFollowing(), 2).All(ctx); err != nil || len(matches) != 1 || matches[0].ID != 1 {
		t.Fatal("following minimum", matches, err)
	}
	if rows, err := networkRoot.WhereHas(u.WithProfile()).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 2 {
		t.Fatal("dependent filter", rows, err)
	}
	if rows, err := (Ticket{}).Query(tx).WhereMissing(Ticket{}.WithAssignedTo()).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 11 {
		t.Fatal("nullable inverse", rows, err)
	}
	counter.count = 0
	ordered := User{}.WithFollowing(User{}.WithCreatedTickets()).OrderByDesc("id")
	network, err := User{}.Query(tx.Session(&gorm.Session{Logger: counter})).With(ordered).All(ctx)
	if err != nil || len(network) != 2 || len(network[0].Following) != 2 || network[0].Following[0].ID != 2 || network[0].Following[1].ID != 1 || len(network[0].Following[1].CreatedTickets) != 1 || counter.count != 4 {
		t.Fatal(network, counter.count, err)
	}
	counter.count = 0
	top, err := User{}.Query(tx.Session(&gorm.Session{Logger: counter})).With(ordered.Limit(1)).All(ctx)
	if err != nil || len(top) != 2 || len(top[0].Following) != 1 || top[0].Following[0].ID != 2 || len(top[1].Following) != 1 || top[1].Following[0].ID != 2 || counter.count != 4 {
		t.Fatal("ranked shared targets", top, counter.count, err)
	}
	subset, err := User{}.Query(tx).With(ordered.Where("id = ?", 1).Limit(1)).All(ctx)
	if err != nil || len(subset[0].Following) != 1 || subset[0].Following[0].ID != 1 || len(subset[1].Following) != 0 {
		t.Fatal("filter before ranking", subset, err)
	}
	filtered, err := User{}.Query(tx).With(ordered.Where("id = ?", 1)).All(ctx)
	if err != nil || len(filtered[0].Following) != 1 || filtered[1].Following == nil || len(filtered[1].Following) != 0 {
		t.Fatal(filtered, err)
	}
	if err := links.Replace(ctx, 2, 99); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing target", err)
	}
	if n, err := (Follow{}).Query(tx).Where("follower_id = ?", 1).Count(ctx); err != nil || n != 2 {
		t.Fatal("replace rollback", n, err)
	}
	if err := links.Replace(ctx, 2, 2); err != nil {
		t.Fatal(err)
	}
	var label string
	if err := tx.Table("follows").Where("id = ?", 30).Pluck("label", &label).Error; err != nil || label != "keep" {
		t.Fatal("lost pivot metadata", label, err)
	}
	if err := links.Detach(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if n, err := (Follow{}).Query(tx).Count(ctx); err != nil || n != 1 {
		t.Fatal("shared target lost", n, err)
	}
	if err := second.EditFollowing(tx).Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := (Follow{}).Query(tx).Count(ctx); err != nil || n != 0 {
		t.Fatal("clear", n, err)
	}
	if n, err := (User{}).Query(tx).Count(ctx); err != nil || n != 2 {
		t.Fatal("deleted target", n, err)
	}
	if err := (User{ID: 99}).EditFollowing(tx).Clear(ctx); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing owner", err)
	}

	tickets, err := Ticket{}.Query(tx).WithCreatedBy().WithAssignedTo().All(ctx)
	if err != nil || len(tickets) != 2 || tickets[0].CreatedBy == nil || tickets[0].CreatedBy.ID != 1 || tickets[0].AssignedTo == nil || tickets[0].AssignedTo.ID != 2 || tickets[1].AssignedTo != nil {
		t.Fatal(tickets, err)
	}
	if _, err := (User{}).Query(tx).With(User{}.WithProfile().Limit(1)).First(ctx); err == nil {
		t.Fatal("accepted limit on a unique relation")
	}
	if _, err := (User{}).Query(tx).With(User{}.WithFollowing().OrderBy("unknown").Limit(1)).All(ctx); err == nil {
		t.Fatal("accepted unknown target order")
	}
	profile, err := Profile{}.Query(tx).WithUser().ByID(ctx, 20)
	if err != nil || profile.User == nil || profile.User.ID != 2 || profile.CreatedAt.IsZero() || profile.ReviewedAt != nil {
		t.Fatal(profile, err)
	}
	if err := tx.Exec("INSERT INTO profiles (id,user_id) VALUES (21,2)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (User{}).Query(tx).WithProfile().ByID(ctx, 2); err == nil || !strings.Contains(err.Error(), "at most one") {
		t.Fatal(err)
	}
	if err := tx.Exec("WITH RECURSIVE ids(i) AS (VALUES(3) UNION ALL SELECT i+1 FROM ids WHERE i<300) INSERT INTO users SELECT i FROM ids").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO follows(follower_id,followed_id) SELECT 1,id FROM users").Error; err != nil {
		t.Fatal(err)
	}
	counter.count = 0
	large, err := User{}.Query(tx.Session(&gorm.Session{Logger: counter})).With(User{}.WithFollowing().OrderByDesc("id")).ByID(ctx, 1)
	if err != nil || len(large.Following) != 300 || counter.count != 3 {
		t.Fatal(len(large.Following), counter.count, err)
	}
	for i, user := range large.Following {
		if user.ID != int64(300-i) {
			t.Fatalf("target %d has ID %d", i, user.ID)
		}
	}

}
