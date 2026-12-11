// Package dashboard combines uptime and accounts data for the status page.
package dashboard

import (
	"context"

	"github.com/goforj/orm/examples/dashboard/accounts"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// Row holds a monitor with its check history and optional owner.
type Row struct {
	Monitor uptime.Monitor
	Owner   *accounts.User
}

// Monitors returns the first limit monitors with their checks and optional owners.
func Monitors(ctx context.Context, db *gorm.DB, limit int) ([]Row, error) {
	monitors, err := uptime.Monitor{}.Query(db).WithChecks().Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, m := range monitors {
		if m.OwnerID != nil {
			ids = append(ids, *m.OwnerID)
		}
	}
	owners, err := accounts.User{}.Query(db).ByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, len(monitors))
	for i, m := range monitors {
		rows[i].Monitor = m
		if m.OwnerID != nil {
			rows[i].Owner = owners[*m.OwnerID]
		}
	}
	return rows, nil
}

// EnabledMonitors loads the histories and notes shown for active endpoints.
func EnabledMonitors(ctx context.Context, db *gorm.DB) ([]uptime.Monitor, error) {
	check := uptime.Check{}
	return uptime.Monitor{}.Query(db).
		Where("enabled = ?", true).
		WithChecks(check.WithNotes()).
		All(ctx)
}
