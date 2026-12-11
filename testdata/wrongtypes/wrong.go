// Package wrongtypes contains intentional compile failures for the typed store.
package wrongtypes

import (
	"context"

	"github.com/goforj/orm"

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

// wrongPatch uses a misspelled column, a value of the wrong type, and changes intended for another model.
func wrongPatch(ctx context.Context, q uptime.MonitorQuery) {
	_ = uptime.MonitorPatch{LastStats: orm.Set("up")}
	_ = uptime.MonitorPatch{Enabled: orm.Set("yes")}
	_ = q.Patch(ctx, uptime.CheckPatch{}, 1)
}
