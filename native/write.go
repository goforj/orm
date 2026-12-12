package native

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// Change is implemented by generated update structs, including explicit zero values.
type Change interface{ Assignments() ([]string, []any) }

// BeforeCreator can normalize a record or reject an insert before binding.
type BeforeCreator interface {
	BeforeCreate(context.Context, DB) error
}

// AfterCreator sees the assigned ID before the transaction commits.
type AfterCreator interface {
	AfterCreate(context.Context, DB) error
}

// writable prevents read modifiers and missing predicates from widening writes.
func (q Query[T]) writable(filtered bool) error {
	if q.err != nil {
		return q.err
	}
	if (len(q.filters) > 0) != filtered || q.offset != 0 || q.limit >= 0 || q.order != "" || q.lock || len(q.loads) > 0 {
		return errors.New("unsafe write scope")
	}
	return nil
}

// Update accepts only mapped non-key fields.
func (q Query[T]) Update(ctx context.Context, change Change) (int64, error) {
	cols, args := change.Assignments()
	if len(cols) == 0 || len(args) != len(cols) {
		return 0, errors.New("invalid change")
	}
	return q.modify(ctx, "update", cols, args)
}

// Delete requires an explicit filter.
func (q Query[T]) Delete(ctx context.Context) (int64, error) {
	if col := q.model.Deleted; col != "" {
		return q.modify(ctx, "delete", []string{col}, []any{time.Now().UTC()})
	}
	return q.modify(ctx, "delete", nil, nil)
}

// modify passes affected counts to policy hooks before committing.
func (q Query[T]) modify(ctx context.Context, op string, cols []string, values []any) (int64, error) {
	if err := q.writable(true); err != nil {
		return 0, err
	}
	var n int64
	err := q.db.run(ctx, q.model.Name, op, true, false, func(ctx context.Context, d DB, e *Event) error {
		q, err := q.secure(ctx, d, true)
		if err != nil {
			return err
		}
		name, err := d.table(q.model.Name)
		if err != nil {
			return err
		}
		var b strings.Builder
		if op == "delete" && len(cols) == 0 {
			b.WriteString("DELETE FROM " + name)
		} else {
			b.WriteString("UPDATE " + name + " SET ")
			for i, col := range cols {
				if q.protected(col) || op == "update" && !q.model.writable(col) || slices.Contains(cols[:i], col) {
					return errors.New("invalid update column")
				}
				id, err := d.quote(col)
				if err != nil {
					return err
				}
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(id + "=" + d.param(i+1))
			}
		}
		args, err := q.filtersSQL(ctx, &b, slices.Clip(values))
		if err != nil {
			return err
		}
		result, err := d.conn().ExecContext(ctx, b.String(), args...)
		if err != nil {
			return err
		}
		n, err = result.RowsAffected()
		e.Rows = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Insert publishes the generated key only after the operation succeeds.
func (q Query[T]) Insert(ctx context.Context, row *T) error {
	if row == nil {
		return errors.New("missing row")
	}
	rows := []T{*row}
	if err := q.InsertMany(ctx, rows); err != nil {
		return err
	}
	*row = rows[0]
	return nil
}

// InsertMany retains input order without assuming consecutive generated IDs.
func (q Query[T]) InsertMany(ctx context.Context, rows []T) error {
	if err := q.writable(false); err != nil || len(rows) == 0 {
		return err
	}
	if q.model.ID == nil {
		return q.batch(ctx, rows, "", "")
	}
	pending := slices.Clone(rows)
	for i := range pending {
		if *q.model.ID(&pending[i]) != 0 {
			return errors.New("expected unset key")
		}
	}
	_, before := any(&pending[0]).(BeforeCreator)
	_, after := any(&pending[0]).(AfterCreator)
	err := q.db.run(ctx, q.model.Name, "create", true, len(rows) > 1 || before || after, func(ctx context.Context, d DB, e *Event) error {
		q, err := q.secure(ctx, d, true)
		if err != nil {
			return err
		}
		if d.cfg.Dialect == Postgres && len(pending) > 1 && !before && !after {
			if err := q.postgresKeys(ctx, d, pending); err != nil {
				return err
			}
			e.Rows = int64(len(pending))
			return nil
		}
		query, err := q.insertSQL(d, 1, true, "")
		if err != nil {
			return err
		}
		args := make([]any, len(q.model.insertColumns()))
		exec := d.conn().ExecContext
		if d.cfg.Dialect == MySQL && len(rows) > 1 {
			stmt, err := d.tx.PrepareContext(ctx, query)
			if err != nil {
				return err
			}
			defer stmt.Close()
			exec = func(ctx context.Context, _ string, a ...any) (sql.Result, error) { return stmt.ExecContext(ctx, a...) }
		}
		for i := range pending {
			row := &pending[i]
			if h, ok := any(row).(BeforeCreator); ok {
				if err := h.BeforeCreate(ctx, d); err != nil {
					return err
				}
			}
			id := q.model.ID(row)
			if *id != 0 {
				return errors.New("hook changed generated key")
			}
			q.model.Values(row, args)
			if err := q.validateValues(args); err != nil {
				return err
			}
			if d.cfg.Dialect == MySQL {
				result, err := exec(ctx, query, args...)
				if err != nil {
					return err
				}
				n, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if n != 1 {
					return errors.New("missing generated row")
				}
				*id, err = result.LastInsertId()
				if err != nil {
					return err
				}
			} else if err := d.conn().QueryRowContext(ctx, query, args...).Scan(id); err != nil {
				return err
			}
			if h, ok := any(row).(AfterCreator); ok {
				key := *id
				if err := h.AfterCreate(ctx, d); err != nil {
					return err
				}
				if *id != key {
					return errors.New("hook changed assigned key")
				}
			}
			e.Rows++
		}
		return nil
	})
	if err == nil {
		copy(rows, pending)
	}
	return err
}

// insertSQL emits numbered placeholders without reparsing user SQL.
func (q Query[T]) insertSQL(d DB, n int, exact bool, suffix string) (string, error) {
	name, err := d.table(q.model.Name)
	if err != nil {
		return "", err
	}
	cols := q.model.insertColumns()
	if len(cols) == 0 {
		return "", errors.New("no writable columns")
	}
	fields, err := d.columns(cols)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(64 + n*len(cols)*6)
	b.WriteString("INSERT INTO " + name + " (" + fields + ") VALUES ")
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		for j := range cols {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(d.param(i*len(cols) + j + 1))
		}
		b.WriteByte(')')
	}
	if exact && d.cfg.Dialect != MySQL {
		key, err := d.quote(q.model.Columns[0])
		if err != nil {
			return "", err
		}
		b.WriteString(" RETURNING " + key)
	}
	b.WriteString(suffix)
	return b.String(), nil
}

// InsertManyWithoutIDs runs operation hooks but rejects models needing per-row callbacks.
func (q Query[T]) InsertManyWithoutIDs(ctx context.Context, rows []T) error {
	return q.batch(ctx, rows, "", "")
}

// UpsertMany targets one unique column on engines supporting explicit targets.
func (q Query[T]) UpsertMany(ctx context.Context, rows []T, target, update string) error {
	if q.db.cfg.Dialect == MySQL || target == update || !slices.Contains(q.model.insertColumns(), target) || !q.model.writable(update) {
		return errors.New("unsupported conflict target")
	}
	return q.batch(ctx, rows, target, update)
}

// batch keeps all chunks on the selected writer and rolls back partial failures.
func (q Query[T]) batch(ctx context.Context, rows []T, target, update string) error {
	if err := q.writable(false); err != nil || len(rows) == 0 {
		return err
	}
	_, before := any(&rows[0]).(BeforeCreator)
	_, after := any(&rows[0]).(AfterCreator)
	if before || after {
		return errors.New("row hooks require InsertMany")
	}
	width := len(q.model.insertColumns())
	if width < 1 || width > 900 {
		return errors.New("unsupported row width")
	}
	for i := range rows {
		if q.model.ID != nil && *q.model.ID(&rows[i]) != 0 {
			return errors.New("batch requires unset keys")
		}
	}
	op := "create"
	if target != "" {
		op = "upsert"
	}
	return q.db.run(ctx, q.model.Name, op, true, true, func(ctx context.Context, d DB, e *Event) error {
		q, err := q.secure(ctx, d, true)
		if err != nil {
			return err
		}
		if target != "" && (len(q.rules) > 0 || q.model.Deleted != "") {
			return ErrScope
		}
		suffix := ""
		if target != "" {
			a, err := d.quote(target)
			if err != nil {
				return err
			}
			b, err := d.quote(update)
			if err != nil {
				return err
			}
			suffix = " ON CONFLICT (" + a + ") DO UPDATE SET " + b + "=excluded." + b
		}
		size := min(128, 900/width, len(rows))
		args := make([]any, size*width)
		query := ""
		for chunk := range slices.Chunk(rows, size) {
			if query == "" || len(chunk) != size {
				var err error
				query, err = q.insertSQL(d, len(chunk), false, suffix)
				if err != nil {
					return err
				}
			}
			for i := range chunk {
				values := args[i*width : (i+1)*width]
				q.model.Values(&chunk[i], values)
				if err := q.validateValues(values); err != nil {
					return err
				}
			}
			result, err := d.conn().ExecContext(ctx, query, args[:len(chunk)*width]...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != int64(len(chunk)) {
				return errors.New("incomplete batch")
			}
			e.Rows += n
		}
		return nil
	})
}
