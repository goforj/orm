package orm

import (
	"context"
	"errors"
)

// SQLGroup binds handwritten queries without exposing model operations.
type SQLGroup[T any] struct{ db DB }

// BindSQL gives generated SQL groups the caller's pool or active transaction.
func BindSQL[T any](db DB) SQLGroup[T] { return SQLGroup[T]{db: db} }

// queryOwner ties the generated query type to its group at compile time.
func (SQLGroup[T]) queryOwner(*T) {}

// queryOwner ties the generated model builder to its record type.
func (Query[T]) queryOwner(*T) {}

// queryOwner preserves append-only and keyless models as DB.Query targets.
func (AppendQuery[T]) queryOwner(*T) {}

// sqlSession leaves the table empty for reports spanning multiple models.
func (g SQLGroup[T]) sqlSession() (DB, string, error) { return g.db, "", nil }

// sqlSession refuses to drop builder state when the SQL file owns the statement.
func (q Query[T]) sqlSession() (DB, string, error) {
	if q.err != nil {
		return DB{}, "", q.err
	}
	if q.prefix != nil || len(q.filters) != 0 || len(q.loads) != 0 || q.order != "" ||
		q.offset != 0 || q.partition != "" || q.perParent != 0 || q.hint != 0 ||
		q.limit != -1 || q.lock || len(q.rules) != 0 || q.deletedOnly || q.distinct ||
		q.mysqlBatch || q.appendOnly || q.wait != 0 {
		return DB{}, "", errors.New("named SQL requires a fresh model query")
	}
	return q.db, q.model.Name, nil
}

// sqlSource keeps model state validation separate from SQL-only groups.
type sqlSource interface {
	sqlSession() (DB, string, error)
}

// namedSelect uses the normal read lifecycle for a compiled SQLite SELECT.
func namedSelect[S sqlSource](ctx context.Context, source S, text string, args []any, scan func(context.Context, DB, *statementRows, *Event) error) error {
	d, table, err := source.sqlSession()
	if err != nil {
		return err
	}
	if d.cfg.Policy != nil || d.cfg.Table != nil || d.cfg.Resolve != nil || d.shard != "" {
		return ErrScope
	}
	if d.cfg.Dialect != SQLite {
		return errors.New("this statement was generated for SQLite")
	}
	return d.run(ctx, table, "select", false, false, func(ctx context.Context, d DB, e *Event) error {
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
	err := namedSelect(ctx, q, text, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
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
func SQLProjection[S sqlSource, R any](ctx context.Context, q S, text string, one bool, size int, bind func(*R, []any), args ...any) ([]R, error) {
	var result []R
	err := namedSelect(ctx, q, text, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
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
