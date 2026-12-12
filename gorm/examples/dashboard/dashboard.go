// Package dashboard combines uptime and accounts data for the status page.
package dashboard

import (
	"context"

	"github.com/goforj/orm/gorm/examples/dashboard/accounts"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// Row holds a monitor with its check history and optional owner.
type Row struct {
	Monitor uptime.Monitor
	Owner   *accounts.User
}

// Monitors returns the first limit monitors with their checks and optional owners.
func Monitors(ctx context.Context, db *gorm.DB, limit int) ([]Row, error) {
	q := uptime.Monitor{}.Query(db).WithChecks().Limit(limit)
	return monitorRows(ctx, db, q)
}

// OwnerFailures groups enabled monitors by the account responsible for investigating them.
// A nil owner groups monitors with no assigned or available account.
type OwnerFailures struct {
	Owner    *accounts.User
	Monitors []uptime.Monitor
}

// FailuresByOwner reports the newest failed check per enabled monitor after the supplied check ID.
// Groups follow the first appearance of each owner in monitor ID order.
func FailuresByOwner(ctx context.Context, db *gorm.DB, afterCheckID int64) ([]OwnerFailures, error) {
	m := uptime.Monitor{}
	failed := m.WithChecks().Where("status = ? AND id > ?", "down", afterCheckID)
	q := enabled(m.Query(db)).WhereHas(failed).With(failed.OrderByDesc("id").Limit(1))
	rows, err := monitorRows(ctx, db, q)
	if err != nil {
		return nil, err
	}

	groups := make([]OwnerFailures, 0)
	// Each lookup in the same ByIDs result shares one pointer per account.
	index := make(map[*accounts.User]int)
	for _, row := range rows {
		i, ok := index[row.Owner]
		if !ok {
			i = len(groups)
			index[row.Owner] = i
			groups = append(groups, OwnerFailures{Owner: row.Owner})
		}
		groups[i].Monitors = append(groups[i].Monitors, row.Monitor)
	}
	return groups, nil
}

// monitorRows keeps the account lookup in the package that owns both views.
func monitorRows(ctx context.Context, db *gorm.DB, q uptime.MonitorQuery) ([]Row, error) {
	monitors, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(monitors))
	for i := range monitors {
		if id := monitors[i].OwnerID; id != nil {
			ids = append(ids, *id)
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

// enabled preserves any owner filters already applied by the caller.
func enabled(q uptime.MonitorQuery) uptime.MonitorQuery {
	return q.Where("enabled = ?", true)
}

// MonitorFilter describes optional search fields on the owner's dashboard.
type MonitorFilter struct {
	Statuses    []string
	ExcludedIDs []int64
	Search      string
}

// Apply narrows an existing query. A nil status list leaves status unrestricted.
// An explicitly empty list selects no statuses.
func (f MonitorFilter) Apply(q uptime.MonitorQuery) uptime.MonitorQuery {
	if f.Statuses != nil {
		q = q.WhereIn("last_status", f.Statuses)
	}
	if f.Search != "" {
		pattern := "%" + f.Search + "%"
		q = q.Where("name LIKE ? OR last_status LIKE ?", pattern, pattern)
	}
	return q.WhereNotIn("id", f.ExcludedIDs)
}

// EnabledMonitors loads the histories and notes shown for active endpoints.
func EnabledMonitors(ctx context.Context, db *gorm.DB) ([]uptime.Monitor, error) {
	check := uptime.Check{}
	return enabled(uptime.Monitor{}.Query(db)).
		WithChecks(check.WithNotes()).
		All(ctx)
}

// MonitorPage contains the matching total and the requested window of active monitors.
type MonitorPage struct {
	Total    int64
	Monitors []uptime.Monitor
}

// ActivePage returns the total before pagination and can include checks for visible monitors.
func ActivePage(ctx context.Context, db *gorm.DB, offset, size int, withChecks bool) (MonitorPage, error) {
	active := enabled(uptime.Monitor{}.Query(db))
	page := active.OrderBy("name").Offset(offset).Limit(size)
	if withChecks {
		page = page.WithChecks()
	}
	monitors, total, err := page.AllWithCount(ctx)
	if err != nil {
		return MonitorPage{}, err
	}
	return MonitorPage{Total: total, Monitors: monitors}, nil
}
