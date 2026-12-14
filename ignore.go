package orm

import (
	"context"
	"database/sql"
	"errors"
)

// InsertOrIgnore inserts rows in order and keeps the first row for each conflict key.
// Callers supply an exact unique index or omit columns for a caller-assigned primary key.
// The operation is atomic. It never fills generated IDs or runs model create hooks.
func (q Query[T]) InsertOrIgnore(ctx context.Context, rows []T, columns ...string) error {
	if err := checkWrite(q, false); err != nil {
		return err
	}
	if len(columns) == 0 {
		columns = q.model.keys()
	}
	if err := conflictKey(q, columns); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return q.db.run(ctx, q.model.Name, "insert_or_ignore", true, true, func(ctx context.Context, d DB, e *Event) error {
		scoped, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		table, err := d.table(q.model.Name)
		if err != nil {
			return err
		}
		suffix := ""
		if d.cfg.Dialect == MySQL {
			batch, err := mysqlConflict(ctx, scoped, table, columns)
			if err != nil {
				return err
			}
			if batch {
				key, err := d.quote(columns[0])
				if err != nil {
					return err
				}
				suffix = " ON DUPLICATE KEY UPDATE " + key + "=" + key
				return batchConflict(ctx, scoped, e, table, rows, columns, suffix, true)
			}
		} else {
			keys, err := d.columns(columns)
			if err != nil {
				return err
			}
			suffix = " ON CONFLICT (" + keys + ") DO NOTHING"
			if d.cfg.Policy == nil && q.model.Deleted == "" {
				return batchConflict(ctx, scoped, e, table, rows, columns, suffix, true)
			}
		}
		return insertVisible(ctx, scoped, e, table, rows, columns, suffix)
	})
}

// insertVisible verifies hidden conflicts and avoids MySQL's broad INSERT IGNORE,
// which can suppress unrelated constraint failures and truncate invalid data.
func insertVisible[T any](ctx context.Context, q Query[T], e *Event, table string, rows []T, columns []string, suffix string) error {
	d := q.db
	stmt, err := insertInto(q.model, d, table, 1, false, suffix)
	if err != nil {
		return err
	}
	args := make([]any, len(q.model.insertColumns()))
	for i := range rows {
		match, err := bindConflict(q, &rows[i], args, columns, true)
		if err != nil {
			return err
		}
		if d.cfg.Dialect == MySQL {
			exists, err := conflictExists(ctx, match, table)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
		}
		result, err := d.conn().ExecContext(ctx, stmt, args...)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			exists, err := conflictExists(ctx, match, table)
			if err != nil {
				return err
			}
			if !exists {
				return ErrScope
			}
		}
		e.Rows += n
	}
	return nil
}

// conflictExists checks the locked key on the same physical table as the write.
func conflictExists[T any](ctx context.Context, q Query[T], table string) (bool, error) {
	text, params, err := conflictLookup(ctx, q, table, "1")
	if err != nil {
		return false, err
	}
	var found int
	err = q.db.scanRow(ctx, &found, text, params...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
