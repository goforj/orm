package orm

import (
	"context"
	"errors"
)

// checkSQL refuses to drop builder state when the SQL file owns the statement.
func (q Query[T]) checkSQL() error {
	if q.err != nil {
		return q.err
	}
	if q.prefix != nil || len(q.filters) != 0 || len(q.loads) != 0 || q.order != "" ||
		q.offset != 0 || q.partition != "" || q.perParent != 0 || q.hint != 0 ||
		q.limit != -1 || q.lock || len(q.rules) != 0 || q.deletedOnly || q.distinct ||
		q.mysqlBatch || q.appendOnly || q.wait != 0 {
		return errors.New("named SQL requires a fresh model query")
	}
	d := q.db
	if d.cfg.Policy != nil || d.cfg.Table != nil || d.cfg.Resolve != nil || d.shard != "" {
		return ErrScope
	}
	if d.cfg.Dialect != SQLite {
		return errors.New("this statement was generated for SQLite")
	}
	return nil
}

// namedSelect uses the normal read lifecycle for a compiled SQLite SELECT.
// Arbitrary SQL still goes through DB.Raw and its writer transaction.
func (q Query[T]) namedSelect(ctx context.Context, text string, args []any, scan func(context.Context, DB, *statementRows, *Event) error) error {
	if err := q.checkSQL(); err != nil {
		return err
	}
	return q.db.run(ctx, q.model.Name, "select", false, false, func(ctx context.Context, d DB, e *Event) error {
		rows, err := d.querySQL(ctx, d.conn(), text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		if err := scan(ctx, d, &rows, e); err != nil {
			rows.finish(err)
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		return rows.Err()
	})
}

// SQLModels reads a complete model in mapping order using its existing codecs.
func SQLModels[T any](ctx context.Context, q Query[T], text string, one bool, args ...any) ([]T, error) {
	var result []T
	err := q.namedSelect(ctx, text, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
		dest := make([]any, len(q.model.Columns))
		var binary binaryColumns
		result = make([]T, 0)
		for rows.Next() {
			var zero T
			result = append(result, zero)
			q.model.Bind(&result[len(result)-1], dest)
			if len(q.model.Storage) != 0 {
				q.model.bindStorage(q.db.cfg, q.model.Columns, dest)
			}
			binary.bind(dest)
			if err := binary.scanMapped(rows, dest); err != nil {
				return err
			}
			e.Rows++
			if one {
				break
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range result {
			if err := afterFindRow(ctx, d, e, q.model, &result[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SQLProjection scans generated result columns without reflection or a second query client.
func SQLProjection[T, R any](ctx context.Context, q Query[T], text string, one bool, size int, bind func(*R, []any), args ...any) ([]R, error) {
	var result []R
	err := q.namedSelect(ctx, text, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
		dest := make([]any, size)
		result = make([]R, 0)
		for rows.Next() {
			var zero R
			result = append(result, zero)
			bind(&result[len(result)-1], dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			e.Rows++
			if one {
				break
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SQLFirst preserves the same empty-result behavior as First and sqlc :one.
func SQLFirst[R any](rows []R, err error) (R, error) { return firstRow(rows, err) }
