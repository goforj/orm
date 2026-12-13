// Package monitoring keeps the failure-recording policy together in one repository.
package monitoring

import (
	"context"

	"github.com/goforj/orm/gorm/internal/testapp/models"
)

// Repository owns the workflow for recording failed probes.
type Repository struct {
	store *models.Store
}

// NewRepository uses the typed store shared by monitoring workflows.
func NewRepository(store *models.Store) *Repository { return &Repository{store: store} }

// Enabled loads active monitors with their recorded history.
func (r *Repository) Enabled(ctx context.Context) ([]models.Monitor, error) {
	m := r.store.Monitors
	return m.Where(m.Enabled.Eq(true)).With(m.Checks).All(ctx)
}

// RecordFailure inserts an observation and disables the monitor in one GORM transaction.
func (r *Repository) RecordFailure(ctx context.Context, id models.MonitorID, note *string) (models.Check, error) {
	check := models.Check{MonitorID: id, Status: "down", Note: note}
	s := r.store
	err := s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.Checks.Insert(ctx, &check); err != nil {
			return err
		}
		return s.Monitors.Update(ctx, id, s.Monitors.Enabled.Set(false))
	})
	if err != nil {
		return models.Check{}, err
	}
	return check, nil
}
