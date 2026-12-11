// Package wrongtypes contains intentional compile failures for the typed store.
package wrongtypes

import (
	"context"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"github.com/goforj/orm/examples/fieldless"
	"github.com/goforj/orm/internal/testapp/models"
)

// rejected demonstrates mismatched keys, predicates, updates, and navigations.
func rejected(s *models.Store) {
	s.Monitors.ID.Eq(models.CheckID(1))
	s.Monitors.Where(s.Checks.Status.Eq("down"))
	s.Monitors.With(s.Checks.Monitor)
	s.Monitors.Enabled.Set("false")
}

// wrongOwner uses a child key where the collection requires a monitor key.
func wrongOwner(ctx context.Context, store *fieldless.Store, id fieldless.CheckID) {
	store.Monitors.Checks(ctx, id)
}

// wrongBatchKeys attempts to look up checks using monitor IDs.
func wrongBatchKeys(ctx context.Context, s *models.Store) {
	s.Checks.ByIDs(ctx, []models.MonitorID{1})
}

// wrongCheckPath requests a relationship on a note where a check relationship is required.
func wrongCheckPath(q uptime.Monitor) {
	q.WithChecks(uptime.Note{}.WithCheck())
}

// wrongUpdate uses a misspelled setter, a value of the wrong type, and a primary-key setter.
func wrongUpdate(u *uptime.MonitorUpdate) {
	u.SetLastStats("up")
	u.SetEnabled("yes")
	u.SetID(1)
}
