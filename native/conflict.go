package native

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
)

// Conflict specifies an exact unique key and the only fields to replace.
type Conflict struct {
	Columns []string
	Update  []string
}

// UpsertMany handles a single conflict column and one replacement field.
func (q Query[T]) UpsertMany(ctx context.Context, rows []T, target, update string) error {
	return q.Upsert(ctx, rows, Conflict{Columns: []string{target}, Update: []string{update}})
}

// Upsert applies rows in input order without retrieving generated IDs or replaying callbacks.
func (q Query[T]) Upsert(ctx context.Context, rows []T, c Conflict) error {
	if err := q.writable(false); err != nil {
		return err
	}
	fields := q.model.insertColumns()
	if len(c.Columns) == 0 || len(c.Update) == 0 || createHooks(new(T)) {
		return errors.New("invalid upsert shape")
	}
	for i, k := range c.Columns {
		if !slices.Contains(fields, k) || k == q.model.Deleted || slices.Contains(c.Columns[:i], k) {
			return errors.New("invalid conflict key")
		}
	}
	for i, k := range c.Update {
		if !q.model.writable(k) || slices.Contains(c.Columns, k) || slices.Contains(c.Update[:i], k) {
			return errors.New("invalid replacement")
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return q.db.run(ctx, q.model.Name, "upsert", true, true, func(ctx context.Context, d DB, e *Event) error {
		scoped, err := q.secure(ctx, d, true)
		if err != nil {
			return err
		}
		for _, k := range c.Update {
			if scoped.protected(k) {
				return ErrScope
			}
		}
		table, err := d.table(q.model.Name)
		if err != nil {
			return err
		}
		suffix := ""
		if d.cfg.Dialect == MySQL {
			if err := d.uniqueIndex(ctx, table, c.Columns); err != nil {
				return err
			}
		} else {
			keys, err := d.columns(c.Columns)
			if err != nil {
				return err
			}
			sets := make([]string, len(c.Update))
			for i, k := range c.Update {
				name, err := d.quote(k)
				if err != nil {
					return err
				}
				sets[i] = name + "=excluded." + name
			}
			suffix = " ON CONFLICT (" + keys + ") DO UPDATE SET " + strings.Join(sets, ",")
			var guards []string
			for _, rule := range scoped.rules {
				col, _ := d.quote(rule.Column)
				guards = append(guards, table+"."+col+"=excluded."+col)
			}
			if q.model.Deleted != "" {
				col, _ := d.quote(q.model.Deleted)
				guards = append(guards, table+"."+col+" IS NULL")
			}
			if len(guards) > 0 {
				suffix += " WHERE " + strings.Join(guards, " AND ")
			}
		}
		insert, err := q.insertSQL(d, 1, false, suffix)
		if err != nil {
			return err
		}
		args := make([]any, len(fields))
		for i := range rows {
			if q.model.ID != nil && *q.model.ID(&rows[i]) != 0 {
				return errors.New("upsert requires unset generated keys")
			}
			q.model.Values(&rows[i], args)
			if err := scoped.validateValues(args); err != nil {
				return err
			}
			match := scoped
			for _, col := range c.Columns {
				j := slices.Index(fields, col)
				v, err := driver.DefaultParameterConverter.ConvertValue(args[j])
				if err != nil || v == nil {
					return errors.New("invalid conflict value")
				}
				args[j] = v
				if d.cfg.Dialect == MySQL {
					match = match.Where(col+" = ?", v)
				}
			}
			if d.cfg.Dialect == MySQL {
				updated, err := match.replaceExisting(ctx, c.Update, args)
				if err != nil {
					return err
				}
				if updated {
					e.Rows++
					continue
				}
			}
			result, err := d.conn().ExecContext(ctx, insert, args...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrScope
			}
			e.Rows++
		}
		return nil
	})
}

// replaceExisting avoids MySQL's implicit choice of any conflicting unique index.
// A concurrent insert or a hidden key can fail the following INSERT, never redirect it.
func (q Query[T]) replaceExisting(ctx context.Context, cols []string, args []any) (bool, error) {
	text, params, err := q.ForUpdate().selectSQL(ctx, q.db, "1", false)
	if err != nil {
		return false, err
	}
	var found int
	err = q.db.conn().QueryRowContext(ctx, text, params...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	vals := make([]any, len(cols))
	for i, col := range cols {
		vals[i] = args[slices.Index(q.model.insertColumns(), col)]
	}
	return true, q.executeChange(ctx, q.db, &Event{}, "update", cols, vals)
}

// uniqueIndex also works on connection-local temporary tables absent from information_schema.
func (d DB) uniqueIndex(ctx context.Context, table string, keys []string) error {
	rows, err := d.conn().QueryContext(ctx, "SHOW INDEX FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]sql.NullString, len(names))
	dest := make([]any, len(names))
	for i := range vals {
		dest[i] = &vals[i]
	}
	indexes := map[string]map[string]bool{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		var key, col string
		unique, full := false, false
		for i, n := range names {
			switch n {
			case "Key_name":
				key = vals[i].String
			case "Column_name":
				col = vals[i].String
			case "Non_unique":
				unique = vals[i].String == "0"
			case "Sub_part":
				full = !vals[i].Valid
			}
		}
		if !unique {
			continue
		}
		if indexes[key] == nil {
			indexes[key] = map[string]bool{}
		}
		if !full {
			col = ""
		}
		indexes[key][col] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, idx := range indexes {
		if len(idx) != len(keys) {
			continue
		}
		valid := true
		for _, key := range keys {
			valid = valid && idx[key]
		}
		if valid {
			return nil
		}
	}
	return errors.New("no matching unique index")
}
