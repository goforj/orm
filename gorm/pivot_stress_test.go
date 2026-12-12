package orm_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/goforj/orm/gorm"
	"gorm.io/gorm"
)

// TestConcurrentPivot checks competing edits to the same owner on independent connections.
func TestConcurrentPivot(t *testing.T) {
	// SQLite has no SELECT FOR UPDATE. Acquire its write lock before reading membership.
	file := filepath.Join(t.TempDir(), "pivot.db") + "?_txlock=immediate&_pragma=busy_timeout(10000)"
	for _, d := range writeDialects(file) {
		t.Run(d.Name(), func(t *testing.T) {
			db, table := openCounterTable(t, d)
			checkConcurrentPivot(t, db, table)
		})
	}
}

// checkConcurrentPivot accepts either serial order but rejects mixed membership and lost link metadata.
func checkConcurrentPivot(t *testing.T, db *gorm.DB, table string) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	nodes := make([]counter, 6)
	if err := counters(db, table).InsertMany(ctx, nodes); err != nil {
		t.Fatal(err)
	}
	links := table + "_links"
	if err := db.Exec("CREATE TABLE " + links + " (owner_id BIGINT, member_id BIGINT, priority INTEGER DEFAULT 0, PRIMARY KEY(owner_id,member_id))").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP TABLE " + links).Error; err != nil {
			t.Error(err)
		}
	})
	owner, other, keep := nodes[0].ID, nodes[1].ID, nodes[2].ID
	a, b, c := nodes[3].ID, nodes[4].ID, nodes[5].ID
	if err := db.Exec("INSERT INTO "+links+" VALUES (?,?,7),(?,?,9)", owner, keep, other, a).Error; err != nil {
		t.Fatal(err)
	}
	// Reserve both connections before starting either edit so pool reuse cannot serialize the test.
	pin := func() orm.Pivot[int64, int64] {
		t.Helper()
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		bound := db.WithContext(ctx)
		bound.Statement.ConnPool = conn
		return orm.JoinMembership[int64, int64](bound, owner, table, "id", table, "id", links, "owner_id", "member_id")
	}
	left, right := pin(), pin()
	race := func(left, right func() error) {
		t.Helper()
		start := make(chan struct{})
		done := make(chan error, 2)
		for _, edit := range []func() error{left, right} {
			go func() { <-start; done <- edit() }()
		}
		close(start)
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	members := func() []int64 {
		t.Helper()
		var ids []int64
		if err := db.Table(links).Where("owner_id = ?", owner).Order("member_id").Pluck("member_id", &ids).Error; err != nil {
			t.Fatal(err)
		}
		return ids
	}
	for range 4 {
		race(func() error { return left.Attach(ctx, a, b, a) }, func() error { return right.Attach(ctx, b, c) })
		if got := members(); !slices.Equal(got, []int64{keep, a, b, c}) {
			t.Fatal("attach", got)
		}
		race(func() error { return left.Replace(ctx, keep, a) }, func() error { return right.Replace(ctx, keep, b, c) })
		if got := members(); !slices.Equal(got, []int64{keep, a}) && !slices.Equal(got, []int64{keep, b, c}) {
			t.Fatal("replace", got)
		}
		race(func() error { return left.Detach(ctx, a, b) }, func() error { return right.Detach(ctx, b, c) })
		if got := members(); !slices.Equal(got, []int64{keep}) {
			t.Fatal("detach", got)
		}
	}
	var priorities []int
	if err := db.Table(links).Order("owner_id").Pluck("priority", &priorities).Error; err != nil || !slices.Equal(priorities, []int{7, 9}) {
		t.Fatal(priorities, err)
	}
}
