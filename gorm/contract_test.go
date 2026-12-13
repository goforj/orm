package orm_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/internal/fixture"
	"github.com/goforj/orm/gorm/internal/testapp/models"
	"github.com/goforj/orm/gorm/internal/testapp/monitoring"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestContract runs the same workflow and failure cases against both real dialects.
func TestContract(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { contract(t, sqlite.Open(":memory:?_pragma=foreign_keys(1)")) })
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("ORM_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("set ORM_POSTGRES_DSN to test PostgreSQL")
		}
		contract(t, postgres.Open(dsn))
	})
}

// collectionReads includes the root and each 300-owner relationship in the contract fixture.
func collectionReads(db *gorm.DB, depth int) int {
	if db.Name() == "sqlite" {
		return 1 + 2*depth
	}
	return 1 + depth
}

// contract checks the application result, the number of reads, and persisted side effects.
func contract(t *testing.T, dialect gorm.Dialector) {
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if dialect.Name() == "postgres" {
		t.Run("returning_integer_widths", func(t *testing.T) { checkReturningKeys(t, db) })
	}
	t.Run("references", func(t *testing.T) { checkReferences(t, db) })
	if err := fixture.Migrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	s := models.NewStore(db)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a := models.Monitor{Name: "checkout", Enabled: true}
	a.Checks = []models.Check{{Status: "unsaved"}}
	b := models.Monitor{Name: "search", Enabled: true}
	must(s.Monitors.Insert(ctx, &a))
	must(s.Monitors.Insert(ctx, &b))
	if a.ID == 0 || b.ID == a.ID {
		t.Fatal("generated monitor keys", a.ID, b.ID)
	}
	checks, err := s.Checks.All(ctx)
	must(err)
	if len(checks) != 0 {
		t.Fatal("insert saved associations")
	}
	repo := monitoring.NewRepository(s)
	note := "timeout"
	failed, err := repo.RecordFailure(ctx, a.ID, &note)
	must(err)
	if failed.ID == 0 {
		t.Fatal("generated check key")
	}
	rc := s.Checks
	got, err := rc.With(rc.Monitor).ByID(ctx, failed.ID)
	must(err)
	if got.Monitor == nil || got.Monitor.ID != a.ID || got.Monitor.Enabled || got.Note == nil || *got.Note != note {
		t.Fatal(got)
	}
	must(rc.Update(ctx, got.ID, rc.Note.Set(nil), rc.Status.Set("")))
	got, err = rc.ByID(ctx, got.ID)
	must(err)
	if got.Status != "" || got.Note != nil || got.Monitor != nil {
		t.Fatal(got)
	}
	enabled, err := repo.Enabled(ctx)
	must(err)
	if len(enabled) != 1 || enabled[0].ID != b.ID || enabled[0].Checks == nil || len(enabled[0].Checks) != 0 {
		t.Fatal(enabled)
	}
	// A database constraint failure must propagate and leave the monitor intact.
	if err := s.Monitors.Delete(ctx, a.ID); err == nil {
		t.Fatal("deleted referenced monitor")
	}
	if _, err := repo.RecordFailure(ctx, 999, nil); err == nil {
		t.Fatal("insert with missing parent")
	}
	reads := 0
	must(db.Callback().Row().After("gorm:row").Register("poc:count_reads", func(*gorm.DB) { reads++ }))
	root := s.Monitors.With(s.Monitors.Checks)
	parents, err := root.All(ctx)
	must(err)
	if len(parents) != 2 || len(parents[0].Checks) != 1 || reads != 2 {
		t.Fatal(parents, reads)
	}
	reads = 0
	empty, err := root.Where(s.Monitors.ID.Eq(999)).All(ctx)
	must(err)
	if len(empty) != 0 || reads != 1 {
		t.Fatal(empty, reads)
	}
	must(db.Transaction(func(tx *gorm.DB) error {
		txStore := models.NewStore(tx)
		for i := 0; i < 298; i++ {
			m := models.Monitor{Name: fmt.Sprint(i)}
			if err := txStore.Monitors.Insert(ctx, &m); err != nil {
				return err
			}
		}
		return nil
	}))
	reads = 0
	parents, err = root.All(ctx)
	must(err)
	if len(parents) != 300 || reads != collectionReads(db, 1) {
		t.Fatal(len(parents), reads)
	}
	t.Logf("300 parents, one collection: %d SELECTs", reads)
	checkFieldless(t, db, &reads)
	checkNestedLoads(t, db, &reads)
	rejected := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		txStore := models.NewStore(tx)
		if err := txStore.Checks.Insert(ctx, &models.Check{MonitorID: b.ID, Status: "temporary"}); err != nil {
			return err
		}
		if err := txStore.Monitors.Update(ctx, b.ID, txStore.Monitors.Enabled.Set(false)); err != nil {
			return err
		}
		inside, err := txStore.Monitors.With(txStore.Monitors.Checks).ByID(ctx, b.ID)
		if err != nil {
			return err
		}
		if inside.Enabled || len(inside.Checks) != 1 {
			return errors.New("transaction did not see its writes")
		}
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatal(err)
	}
	outside, err := root.ByID(ctx, b.ID)
	must(err)
	if !outside.Enabled || len(outside.Checks) != 0 {
		t.Fatal(outside)
	}
	checkModelRelations(t, ctx, s, a, b, got, &reads)
	must(rc.Delete(ctx, got.ID))
	must(s.Monitors.Delete(ctx, a.ID))
	for _, err := range []error{s.Monitors.Delete(ctx, a.ID), s.Monitors.Update(ctx, a.ID, s.Monitors.Enabled.Set(false))} {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal(err)
		}
	}
	_, err = root.ByID(ctx, a.ID)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal(err)
	}
	other := models.NewStore(db)
	for _, err := range []error{
		s.Monitors.Update(ctx, b.ID, s.Monitors.ID.Set(999)), s.Monitors.Update(ctx, b.ID, s.Monitors.Name.Set("a"), s.Monitors.Name.Set("b")),
		s.Monitors.Update(ctx, b.ID, other.Monitors.Name.Set("a")), s.Monitors.Insert(ctx, nil), s.Monitors.Insert(ctx, &b),
	} {
		if err == nil {
			t.Fatal("invalid operation passed")
		}
	}
	_, err = s.Monitors.Where(other.Monitors.ID.Eq(1)).All(ctx)
	if err == nil {
		t.Fatal("foreign predicate")
	}
	_, err = s.Monitors.With(other.Monitors.Checks).All(ctx)
	if err == nil {
		t.Fatal("foreign relation")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = root.All(canceled)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	unavailable := models.OpenStore(func(context.Context) (*gorm.DB, error) { return nil, rejected }, s.Transaction)
	_, err = unavailable.Monitors.All(ctx)
	if !errors.Is(err, rejected) {
		t.Fatal(err)
	}
}

// TestFailedRelationReturnsNoParents rejects partial graphs when the second SELECT fails.
func TestFailedRelationReturnsNoParents(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if err := fixture.Migrate(db); err != nil {
		t.Fatal(err)
	}
	s := models.NewStore(db)
	ctx := t.Context()
	m := models.Monitor{Name: "partial"}
	if err := s.Monitors.Insert(ctx, &m); err != nil {
		t.Fatal(err)
	}
	c := models.Check{MonitorID: m.ID + 1, Status: "orphan"}
	if err := s.Checks.Insert(ctx, &c); err != nil {
		t.Fatal(err)
	}
	if cs, err := s.Checks.With(s.Checks.Monitor).All(ctx); err == nil || cs != nil {
		t.Fatal(cs, err)
	}
	if err := db.Exec("DROP TABLE monitor_checks").Error; err != nil {
		t.Fatal(err)
	}
	if ms, err := s.Monitors.With(s.Monitors.Checks).All(ctx); err == nil || ms != nil {
		t.Fatal(ms, err)
	}
}

// checkModelRelations exercises all legacy relationship shapes through the model-owned declarations.
func checkModelRelations(t *testing.T, ctx context.Context, s *models.Store, a, b models.Monitor, c models.Check, reads *int) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := models.Profile{MonitorID: a.ID, Label: "critical"}
	must(s.Profiles.Insert(ctx, &p))
	got, err := s.Monitors.With(s.Monitors.Profile).ByID(ctx, a.ID)
	must(err)
	if got.Profile == nil || got.Profile.ID != p.ID {
		t.Fatal(got)
	}
	empty, err := s.Monitors.With(s.Monitors.Profile).ByID(ctx, b.ID)
	must(err)
	if empty.Profile != nil {
		t.Fatal(empty)
	}
	profile, err := s.Profiles.With(s.Profiles.Monitor).ByID(ctx, p.ID)
	must(err)
	if profile.Monitor == nil || profile.Monitor.ID != a.ID {
		t.Fatal(profile)
	}
	if err := s.Profiles.Insert(ctx, &models.Profile{MonitorID: a.ID}); err == nil {
		t.Fatal("one-to-one uniqueness")
	}
	tag := models.Tag{Name: "production"}
	must(s.Tags.Insert(ctx, &tag))
	first := models.MonitorTag{MonitorID: a.ID, TagID: tag.ID}
	second := models.MonitorTag{MonitorID: b.ID, TagID: tag.ID}
	must(s.MonitorTags.Insert(ctx, &first))
	must(s.MonitorTags.Insert(ctx, &second))
	*reads = 0
	got, err = s.Monitors.With(s.Monitors.Tags).ByID(ctx, a.ID)
	must(err)
	if len(got.Tags) != 1 || got.Tags[0].ID != tag.ID || *reads != 3 {
		t.Fatal(got, *reads)
	}
	tg, err := s.Tags.With(s.Tags.Monitors).ByID(ctx, tag.ID)
	must(err)
	if len(tg.Monitors) != 2 || tg.Monitors[0].ID != a.ID || tg.Monitors[1].ID != b.ID {
		t.Fatal(tg)
	}
	if int64(a.ID) != int64(c.ID) {
		t.Fatal("fixture needs overlapping numeric IDs for polymorphic owners", a, c)
	}
	n1 := models.Note{OwnerKind: models.MonitorOwner, OwnerID: int64(a.ID), Body: "monitor note"}
	n2 := models.Note{OwnerKind: models.CheckOwner, OwnerID: int64(c.ID), Body: "check note"}
	must(s.Notes.Insert(ctx, &n1))
	must(s.Notes.Insert(ctx, &n2))
	got, err = s.Monitors.With(s.Monitors.Notes).ByID(ctx, a.ID)
	must(err)
	if len(got.Notes) != 1 || got.Notes[0].ID != n1.ID {
		t.Fatal(got)
	}
	check, err := s.Checks.With(s.Checks.Notes).ByID(ctx, c.ID)
	must(err)
	if len(check.Notes) != 1 || check.Notes[0].ID != n2.ID {
		t.Fatal(check)
	}
	graph, err := s.Tags.With(s.Tags.Monitors.With(s.Monitors.Profile.With(s.Profiles.Monitor), s.Monitors.Notes)).ByID(ctx, tag.ID)
	must(err)
	if len(graph.Monitors) != 2 || graph.Monitors[0].Profile == nil || graph.Monitors[0].Profile.Monitor.ID != a.ID || graph.Monitors[1].Profile != nil || len(graph.Monitors[0].Notes) != 1 {
		t.Fatal("nested tag graph", graph)
	}
	must(s.MonitorTags.Delete(ctx, first.ID))
	must(s.Profiles.Delete(ctx, p.ID))
}

// checkReturningKeys verifies the native key values pgx supplies after a map insert.
func checkReturningKeys(t *testing.T, db *gorm.DB) {
	t.Helper()
	type item struct {
		ID    int64
		Label string
	}
	// Each starting value exceeds the range of the next smaller SQL integer type.
	for _, tc := range []struct {
		width string
		first int64
	}{{"smallint", 301}, {"integer", 40001}, {"bigint", 1 << 40}} {
		t.Run(tc.width, func(t *testing.T) {
			name := "items_" + tc.width
			if err := db.Exec(fmt.Sprintf("CREATE TEMP TABLE %s (id %s GENERATED ALWAYS AS IDENTITY (START WITH %d) PRIMARY KEY, label TEXT NOT NULL)", name, tc.width, tc.first)).Error; err != nil {
				t.Fatal(err)
			}
			items := orm.Model(db, name, "id", func(m *item) *int64 { return &m.ID })
			orm.Field(items, "label", func(m *item) *string { return &m.Label })
			row := item{Label: "saved"}
			if err := items.Insert(t.Context(), &row); err != nil || row.ID != tc.first {
				t.Fatal(row, err)
			}
			got, err := items.ByID(t.Context(), row.ID)
			if err != nil || got != row {
				t.Fatal(got, err)
			}
		})
	}
}

// checkReferences uses tables without uniqueness constraints to expose ambiguous references in either direction.
func checkReferences(t *testing.T, db *gorm.DB) {
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMPORARY TABLE owners (id BIGINT, removed TIMESTAMP)")
	exec("CREATE TEMPORARY TABLE profiles (id BIGINT, owner_id BIGINT)")
	exec("INSERT INTO owners VALUES (0, NULL), (1, CURRENT_TIMESTAMP), (2, NULL)")
	exec("INSERT INTO profiles VALUES (10, 0), (11, 1), (12, NULL)")

	type profile struct {
		ID      int64
		OwnerID *int64
	}
	type owner struct {
		ID      int64
		Removed orm.DeletedAt
		Profile *profile
	}
	owners := orm.Model(db, "owners", "id", func(o *owner) *int64 { return &o.ID })
	orm.SoftDeleteField(owners, "removed", func(o *owner) *orm.DeletedAt { return &o.Removed })
	profiles := orm.Model(db, "profiles", "id", func(p *profile) *int64 { return &p.ID })
	key := orm.Field(profiles, "owner_id", func(p *profile) **int64 { return &p.OwnerID })
	child := orm.Reference(owners, func(o *owner, p *profile) { o.Profile = p })
	assigned := make(map[int64]*owner)
	parent := orm.Reference(profiles, func(p *profile, o *owner) { assigned[p.ID] = o })
	orm.HasOne(child, owners.Primary(), orm.Nullable(key), parent)

	ctx := t.Context()
	if _, err := profiles.With(parent).All(ctx); err != nil {
		t.Fatal(err)
	}
	if len(assigned) != 3 || assigned[10] == nil || assigned[10].ID != 0 || assigned[11] != nil || assigned[12] != nil {
		t.Fatalf("zero, hidden and null references: %v", assigned)
	}
	empty, err := owners.With(child).ByID(ctx, 2)
	if err != nil || empty.Profile != nil {
		t.Fatalf("optional profile: %+v, %v", empty, err)
	}
	exec("INSERT INTO profiles VALUES (13, 0)")
	if rows, err := owners.With(child).All(ctx); err == nil || err.Error() != "orm: expected at most one row matching profiles.owner_id" || len(rows) != 0 {
		t.Fatalf("duplicate child: %+v, %v", rows, err)
	}
	exec("INSERT INTO owners VALUES (0, NULL)")
	if rows, err := profiles.With(parent).All(ctx); err == nil || err.Error() != "orm: expected at most one row matching owners.id" || len(rows) != 0 {
		t.Fatalf("duplicate parent: %+v, %v", rows, err)
	}
}
