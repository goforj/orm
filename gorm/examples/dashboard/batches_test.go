package dashboard_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkBatches compares keyset traversal with database order across ties and nullable sort keys.
func checkBatches(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO users VALUES (1,'North'),(2,'South')",
		"INSERT INTO monitors (id,name,owner_id) VALUES (1,'B',NULL),(2,'A',1),(3,'A',1),(4,'A',NULL),(5,'C',2),(6,'C',1)",
		"INSERT INTO checks VALUES (1,3,'fresh')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	root := uptime.Monitor{}.Query(db)
	for _, q := range []uptime.MonitorQuery{
		root, root.OrderByDesc("id"), root.OrderBy("owner_id").OrderByDesc("name"),
		root.OrderByDesc("owner_id").OrderBy("name").Offset(1).Limit(4), root.Limit(0),
	} {
		want, err := q.All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for page, err := range q.Batches(ctx, 2) {
			if err != nil || len(page) > 2 {
				t.Fatal(page, err)
			}
			for i := range page {
				ids = append(ids, page[i].ID)
				page[i].ID = 0
				page[i].Name = "changed"
				if page[i].OwnerID != nil {
					*page[i].OwnerID = 99
				}
			}
		}
		var wantIDs []int64
		for _, m := range want {
			wantIDs = append(wantIDs, m.ID)
		}
		if !slices.Equal(ids, wantIDs) {
			t.Fatal(ids, wantIDs)
		}
	}
	sorted := root.OrderBy("name").Limit(2)
	first, err := sorted.All(ctx)
	if err != nil || len(first) != 2 {
		t.Fatal(first, err)
	}
	next, err := sorted.AllAfter(ctx, first[1])
	if err != nil || len(next) != 2 || next[0].ID != 4 || next[1].ID != 1 {
		t.Fatal(next, err)
	}
	for _, q := range []uptime.MonitorQuery{sorted.Offset(1), root.OrderBy("unknown"), (uptime.Monitor{}).Query(db.Order("name"))} {
		if _, err := q.AllAfter(ctx, first[1]); err == nil {
			t.Fatal("invalid cursor scope")
		}
	}
	for _, size := range []int{0, -1} {
		failures := 0
		for page, err := range root.Batches(ctx, size) {
			if page != nil || err == nil {
				t.Fatal(page, err)
			}
			failures++
		}
		if failures != 1 {
			t.Fatal(size, failures)
		}
	}
	reads := 0
	var queries []string
	if err := db.Callback().Row().After("gorm:row").Register("batch:reads", func(tx *gorm.DB) { reads++; queries = append(queries, strings.ToLower(tx.Statement.SQL.String())) }); err != nil {
		t.Fatal(err)
	}
	for page, err := range root.WithChecks().Batches(ctx, 3) {
		if err != nil || len(page) != 3 || len(page[2].Checks) != 1 {
			t.Fatal(page, err)
		}
		break
	}
	if reads != 2 {
		t.Fatal("early termination fetched more pages", reads)
	}
	queries = nil
	for _, err := range root.Offset(1).Limit(4).Batches(ctx, 2) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "offset") || strings.Contains(queries[1], "offset") || !strings.Contains(queries[1], ">") {
		t.Fatal("expected a keyset seek on the second page", queries)
	}
	queryCtx, cancel := context.WithTimeout(ctx, time.Second*3)
	defer cancel()
	if _, err := root.First(queryCtx); err != nil {
		t.Fatal("connection still occupied", err)
	}
	canceled, stop := context.WithCancel(ctx)
	defer stop()
	var pages, failures int
	for _, err := range root.Batches(canceled, 1) {
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			failures++
			continue
		}
		pages++
		stop()
	}
	if pages != 1 || failures != 1 {
		t.Fatal(pages, failures)
	}
}
