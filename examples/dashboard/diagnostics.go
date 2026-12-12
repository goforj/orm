package dashboard

import (
	"log/slog"
	"time"

	"gorm.io/gorm"
)

// LogModelReads installs a Row callback on the dashboard pool during startup.
// Pass SQL values as bound arguments. SQL fragments supplied by the application appear verbatim.
func LogModelReads(db *gorm.DB, log *slog.Logger, slow time.Duration) error {
	const name = "dashboard:read_timer"
	rows := db.Callback().Row()
	if err := rows.Before("gorm:row").Register(name, func(tx *gorm.DB) {
		if !tx.DryRun {
			tx.Statement.Settings.Store(name, time.Now())
		}
	}); err != nil {
		return err
	}
	return rows.After("gorm:row").Register("dashboard:read_log", func(tx *gorm.DB) {
		value, ok := tx.Statement.Settings.LoadAndDelete(name)
		if !ok || tx.Statement.SQL.Len() == 0 {
			return
		}
		duration := time.Since(value.(time.Time))
		level := slog.LevelInfo
		if tx.Error != nil {
			level = slog.LevelError
		} else if slow > 0 && duration >= slow {
			level = slog.LevelWarn
		}
		log.LogAttrs(tx.Statement.Context, level, "database read",
			slog.Duration("duration", duration),
			slog.String("sql", tx.Statement.SQL.String()))
	})
}
