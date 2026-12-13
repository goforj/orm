package dashboard_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkProjection verifies the SQL column list and the NULL contract on each configured database.
func checkProjection(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	for _, sql := range []string{"INSERT INTO users (id,name) VALUES (0,'Zero')", "INSERT INTO monitors (id,name,owner_id) VALUES (1,'B',NULL),(2,'A',0),(3,'A',0)"} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	q := uptime.Monitor{}.Query(db)
	type Summary struct {
		ID   int64
		Name string
	}
	var statement string
	if err := db.Callback().Row().After("gorm:row").Register("projection:sql", func(tx *gorm.DB) { statement = tx.Statement.SQL.String() }); err != nil {
		t.Fatal(err)
	}
	items, err := orm.Project[Summary](ctx, q.OrderBy("name").Offset(1).Limit(1))
	if err != nil || !reflect.DeepEqual(items, []Summary{{3, "A"}}) || strings.Contains(statement, "owner_id") || strings.Contains(statement, "*") {
		t.Fatal(items, err, statement)
	}
	// A direct field wins over its embedded namesake. The ID still needs the embedded pointer.
	type Identity struct {
		ID   int64
		Name string
	}
	type card struct {
		*Identity
		Name    string
		OwnerID *int64
		Ignored string `gorm:"-"`
	}
	cards, err := orm.Project[card](ctx, q.OrderBy("id").Limit(3))
	if err != nil || len(cards) != 3 {
		t.Fatal(cards, err)
	}
	if cards[0].Identity == nil || cards[0].ID != 1 || cards[0].Name != "B" || cards[0].Identity.Name != "" {
		t.Fatal("embedded projection", cards[0])
	}
	if cards[0].OwnerID != nil || cards[1].OwnerID == nil || *cards[1].OwnerID != 0 {
		t.Fatal("nullable owner", cards)
	}
	if empty, err := orm.Project[Summary](ctx, q.Where("id < ?", 0).Limit(200)); err != nil || empty == nil || cap(empty) != 0 {
		t.Fatal("empty projection", empty, err)
	}
	if empty, err := orm.Values[string](ctx, q.Limit(0), "name"); err != nil || empty == nil || cap(empty) != 0 {
		t.Fatal("empty values", empty, err)
	}
	type requiredOwner struct{ OwnerID int64 }
	if partial, err := orm.Project[requiredOwner](ctx, q.OrderByDesc("id")); err == nil || partial != nil {
		t.Fatal("partial projection on null", partial, err)
	}
	if partial, err := orm.Values[int64](ctx, q.OrderByDesc("id"), "owner_id"); err == nil || partial != nil {
		t.Fatal("partial values on null", partial, err)
	}
	null, err := orm.Value[*int64](ctx, q, "owner_id")
	if err != nil || null != nil {
		t.Fatal(null, err)
	}
	zero, err := orm.Value[*int64](ctx, q.Offset(1), "owner_id")
	if err != nil || zero == nil || *zero != 0 {
		t.Fatal(zero, err)
	}
	if _, err := orm.Value[*int64](ctx, q.Offset(3), "owner_id"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	names, err := orm.DistinctValues[string](ctx, q, "name")
	if err != nil || !reflect.DeepEqual(names, []string{"A", "B"}) {
		t.Fatal(names, err, statement)
	}
	vals, err := orm.Values[string](ctx, q.Where("id > ?", 1).OrderByDesc("id"), "name")
	if err != nil || !reflect.DeepEqual(vals, []string{"A", "A"}) {
		t.Fatal(vals, err)
	}
	sum, err := orm.Sum[int64](ctx, q.Where("id > ?", 1).Offset(80), "id")
	if err != nil || sum != 5 {
		t.Fatal(sum, err)
	}
	avg, err := orm.Avg[float64](ctx, q, "id")
	if err != nil || avg != 2 {
		t.Fatal(avg, err)
	}
	max, err := orm.Max[int64](ctx, q, "id")
	if err != nil || max != 3 {
		t.Fatal(max, err)
	}
	min, err := orm.Min[*int64](ctx, q.Where("id < ?", 0), "id")
	if err != nil || min != nil {
		t.Fatal(min, err)
	}
	type Unknown struct{ Missing string }
	type Empty struct{}
	for _, call := range []func() error{
		func() error { _, err := orm.Project[string](ctx, q); return err },
		func() error { _, err := orm.Project[Empty](ctx, q); return err },
		func() error { _, err := orm.Project[Unknown](ctx, q); return err },
		func() error { _, err := orm.Project[Summary](ctx, q.WithChecks()); return err },
		func() error { _, err := orm.Project[Summary](ctx, q.OrderBy("typo")); return err },
		func() error { _, err := orm.Value[int64](ctx, q, "owner_id"); return err },
		func() error { _, err := orm.Values[string](ctx, q, "not_a_column"); return err },
		func() error { _, err := orm.DistinctValues[string](ctx, q.OrderBy("id"), "name"); return err },
		func() error { _, err := orm.Sum[int64](ctx, q, "not_a_column"); return err },
	} {
		if err := call(); err == nil {
			t.Fatal("invalid projection succeeded")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := orm.Project[Summary](cancelled, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

}
