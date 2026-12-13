package orm_test

import (
	"errors"
	"testing"

	"github.com/goforj/orm/gorm/internal/testapp/models"
	"gorm.io/gorm"
)

// checkNestedLoads verifies shared paths, traversal order, empty branches and chunking on both engines.
func checkNestedLoads(t *testing.T, db *gorm.DB, reads *int) {
	t.Helper()
	ctx := t.Context()
	undo := errors.New("discard nested fixtures")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO monitor_checks (probe_ref,status) SELECT id,'batch' FROM monitors").Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO notes (owner_kind,owner_id,body) SELECT 'check',id,'observed' FROM monitor_checks").Error; err != nil {
			return err
		}
		s := models.NewStore(tx)
		m, c := s.Monitors, s.Checks
		*reads = 0
		query := m.With(m.Checks.With(c.Notes))
		rows, err := query.With(m.Checks).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) != 300 || *reads != collectionReads(db, 2) {
			t.Fatalf("nested load: %d rows, %d queries", len(rows), *reads)
		}
		notes := 0
		for _, monitor := range rows {
			if len(monitor.Checks) == 0 {
				t.Fatal("missing checks", monitor.ID)
			}
			for _, check := range monitor.Checks {
				if check.MonitorID != monitor.ID || len(check.Notes) != 1 {
					t.Fatal("wrong monitor", monitor.ID, check)
				}
				for _, note := range check.Notes {
					if note.OwnerID != int64(check.ID) || note.Body != "observed" {
						t.Fatal("wrong note", note)
					}
					notes++
				}
			}
		}
		if notes != 301 || *reads != collectionReads(db, 2) {
			t.Fatalf("walked %d notes after %d queries", notes, *reads)
		}
		t.Logf("300 monitors, 301 checks, 301 notes: %d SELECTs including traversal", *reads)
		*reads = 0
		one, err := query.With(m.Checks.With(c.Monitor.With(m.Checks))).ByID(ctx, rows[0].ID)
		if err != nil {
			return err
		}
		if *reads != 5 || len(one.Checks) != 2 || len(one.Checks[0].Notes) != 1 || one.Checks[0].Monitor == nil || len(one.Checks[0].Monitor.Checks) != 2 || one.Checks[0].Monitor.Checks[0].Monitor != nil {
			t.Fatal("shared prefix or finite depth", *reads)
		}
		other := models.NewStore(tx)
		if bad, err := m.With(m.Checks.With(other.Checks.Notes)).All(ctx); err == nil || bad != nil {
			t.Fatal("accepted foreign nested relation")
		}
		if err := tx.Exec("DROP TABLE notes").Error; err != nil {
			return err
		}
		if bad, err := query.All(ctx); err == nil || bad != nil {
			t.Fatal("partial results after nested read failed")
		}
		return undo
	})
	if !errors.Is(err, undo) {
		t.Fatal(err)
	}
}
