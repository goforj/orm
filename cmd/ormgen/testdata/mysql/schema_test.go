package monitoring

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/goforj/orm/gorm"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestGeneratedMySQL exercises the freshly generated methods on the tables they came from.
func TestGeneratedMySQL(t *testing.T) {
	db, err := gorm.Open(mysql.Open(os.Getenv("ORM_MYSQL_DSN")))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	ctx := t.Context()
	m := Monitor{Label: "checkout"}
	if err := m.Query(db).Insert(ctx, &m); err != nil || m.ID == 0 {
		t.Fatal(m, err)
	}
	check := Check{MonitorID: m.ID}
	if err := check.Query(db).Insert(ctx, &check); err != nil || check.ID == 0 {
		t.Fatal(check, err)
	}
	when := time.Date(2026, 1, 2, 12, 0, 0, 123456000, time.UTC)
	profile := Profile{MonitorID: &m.ID, ReviewedAt: &when}
	if err := profile.Query(db).Insert(ctx, &profile); err != nil {
		t.Fatal(err)
	}
	peer := Monitor{Label: "other"}
	if err := peer.Query(db).Insert(ctx, &peer); err != nil {
		t.Fatal(err)
	}
	edge := Edge{SourceID: m.ID, TargetID: peer.ID}
	if err := edge.Query(db).Insert(ctx, &edge); err != nil {
		t.Fatal(err)
	}
	if names, err := orm.RelatedMax[*string](ctx, m.Query(db), m.WithPeers().Where("label = ?", peer.Label), "label"); err != nil || names[m.ID] == nil || *names[m.ID] != peer.Label || names[peer.ID] != nil {
		t.Fatal("pivot max", names, err)
	}
	selected, err := m.Query(db).WhereHas(m.WithPeers().Where("label = ?", peer.Label)).All(ctx)
	if err != nil || len(selected) != 1 || selected[0].ID != m.ID {
		t.Fatal("self-filter", selected, err)
	}
	row, err := m.Query(db).With(m.WithPeers().OrderByDesc("label").Where("label = ?", peer.Label)).WithChecks(check.WithMonitor()).WithProfile().ByID(ctx, m.ID)
	if err != nil || len(row.Peers) != 1 || row.Peers[0].ID != peer.ID || len(row.Checks) != 1 || row.Checks[0].ID != check.ID || row.Checks[0].Monitor == nil || row.Checks[0].Monitor.Label != m.Label || row.Profile == nil || row.Profile.ReviewedAt == nil || !row.Profile.ReviewedAt.Equal(when) {
		t.Fatal(row, err)
	}
	members := m.EditPeers(db)
	if err := members.Replace(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := members.Replace(ctx, peer.ID, 123456789); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("missing target", err)
	}
	updated, err := m.Query(db).WithPeers().ByID(ctx, m.ID)
	if err != nil || len(updated.Peers) != 1 || updated.Peers[0].ID != m.ID {
		t.Fatal("replace rollback", updated, err)
	}
	if err := members.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- members.Attach(ctx, peer.ID) }()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil || b != nil {
		t.Fatal(a, b)
	}
	if n, err := (Edge{}).Query(db).Count(ctx); err != nil || n != 1 {
		t.Fatal("concurrent attach", n, err)
	}
	var staged Check
	var duplicateErr error
	err = db.Transaction(func(tx *gorm.DB) error {
		staged = Check{MonitorID: m.ID}
		if err := staged.Query(tx).Insert(ctx, &staged); err != nil {
			return err
		}
		duplicate := Profile{MonitorID: &m.ID}
		duplicateErr = duplicate.Query(tx).Insert(ctx, &duplicate)
		return duplicateErr
	})
	if err == nil || duplicateErr == nil || staged.ID == 0 {
		t.Fatal("expected unique constraint failure on the second write", err)
	}
	if _, err := check.Query(db).ByID(ctx, staged.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("rolled-back child", err)
	}
	if err := check.Query(db).Delete(ctx, check.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := check.Query(db).ByID(ctx, check.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("deleted child", err)
	}
}
