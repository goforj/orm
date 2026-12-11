package dashboard

import (
	"context"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// TaggedMonitors selects each monitor with at least one of the named tags.
func TaggedMonitors(db *gorm.DB, names ...string) uptime.MonitorQuery {
	match := db.Table("monitor_tags AS mt").Select("1").
		Joins("JOIN tags AS t ON t.id = mt.tag_id").
		Where("mt.monitor_id = monitors.id").
		Where("t.name IN ?", names)
	return uptime.Monitor{}.Query(db).Where("EXISTS (?)", match)
}

// TagCount is the number of assigned tags for one monitor.
type TagCount struct {
	MonitorID int64
	Tags      int64
}

// TagCounts includes untagged monitors when minimum is zero.
func TagCounts(ctx context.Context, db *gorm.DB, minimum int) ([]TagCount, error) {
	var counts []TagCount
	err := db.WithContext(ctx).Table("monitors AS m").
		Select("m.id AS monitor_id, COUNT(mt.tag_id) AS tags").
		Joins("LEFT JOIN monitor_tags AS mt ON mt.monitor_id = m.id").
		Group("m.id").Having("COUNT(mt.tag_id) >= ?", minimum).
		Order("m.id").Scan(&counts).Error
	if err != nil {
		return nil, err
	}
	return counts, nil
}
