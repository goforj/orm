package accounts

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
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
		"CREATE TEMP TABLE follows (id INTEGER PRIMARY KEY, follower_id INTEGER NOT NULL, followed_id INTEGER NOT NULL)",
		"INSERT INTO follows VALUES (3,1,2)",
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
	tickets, err := Ticket{}.Query(tx).WithCreatedBy().WithAssignedTo().All(ctx)
	if err != nil || len(tickets) != 2 || tickets[0].CreatedBy == nil || tickets[0].CreatedBy.ID != 1 || tickets[0].AssignedTo == nil || tickets[0].AssignedTo.ID != 2 || tickets[1].AssignedTo != nil {
		t.Fatal(tickets, err)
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
}
