package orm

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// SQLGroup identifies a generated query group without adding record operations.
type SQLGroup[T any] struct{}

// queryOwner ties the generated query type to its group at compile time.
func (SQLGroup[T]) queryOwner(*T) {}

// queryOwner ties the generated model builder to its record type.
func (Query[T]) queryOwner(*T) {}

// queryOwner preserves append-only and keyless models as DB.Query targets.
func (AppendQuery[T]) queryOwner(*T) {}

// Bind checks model state before generated SQL executes on its session.
func (s SQLStatement) Bind[T any](q Query[T]) SQLStatement {
	s.DB = q.db
	s.err = checkNamedQuery(q)
	if s.err == nil {
		s.table = q.model.Name
	}
	return s
}

// checkNamedQuery refuses to silently discard caller-supplied query state.
func checkNamedQuery[T any](q Query[T]) error {
	if q.err != nil {
		return q.err
	}
	var conflict string
	switch {
	case q.prefix != nil || q.filtered():
		conflict = "filters"
	case len(q.loads) != 0:
		conflict = "relationship loads"
	case q.order != "":
		conflict = "sorting"
	case q.limit != -1 || q.offset != 0 || q.hint != 0:
		conflict = "pagination"
	case q.lock || q.wait != 0:
		conflict = "row locks"
	case len(q.rules) != 0 || q.deletedOnly:
		conflict = "visibility rules"
	case q.distinct:
		conflict = "DISTINCT"
	case q.mysqlBatch || q.appendOnly:
		conflict = "write options"
	default:
		return validateMapping(&q, q.db.cfg)
	}
	return fmt.Errorf("named SQL cannot inherit %s. Start with a fresh model query and express the constraint in SQL", conflict)
}

// SQLStatement records the dialect and execution semantics selected by ormgen.
type SQLStatement struct {
	DB         DB
	table      string
	err        error
	Dialect    Dialect
	Text       string
	Write, One bool
}

// UseDialect selects a validated SQL variant for the current session.
// Unlisted drivers still fail the dialect check before execution.
func (stmt *SQLStatement) UseDialect(dialect Dialect, text string) {
	if stmt.DB.cfg.Dialect == dialect {
		stmt.Dialect, stmt.Text = dialect, text
	}
}

// sqlValue defers the codec choice until the caller supplies the transaction.
type sqlValue struct {
	storage FieldStorage
	value   any
}

// Value marks a model field parameter for encoding before execution.
func (SQLStatement) Value[T any](m *Model[T], name string, value any) any {
	return sqlValue{m.Storage[name], value}
}

// run applies the same session restrictions to reads and writes.
// A WITH statement may change rows, so the generator routes it through the writer.
func (stmt *SQLStatement) run(ctx context.Context, args []any, fn func(context.Context, DB, *Event, []any) error) error {
	if stmt.err != nil {
		return stmt.err
	}
	d := stmt.DB
	if d.cfg.Policy != nil || d.cfg.Table != nil || d.cfg.Resolve != nil || d.shard != "" {
		return ErrScope
	}
	if d.cfg.Dialect != stmt.Dialect {
		return fmt.Errorf("orm: statement generated for %s, got %s", stmt.Dialect, d.cfg.Dialect)
	}
	var encoded []any
	for i, arg := range args {
		if value, ok := arg.(sqlValue); ok {
			codec, err := value.storage.resolve(d.cfg)
			if err != nil {
				return err
			}
			if encoded == nil {
				encoded = slices.Clone(args)
			}
			encoded[i], err = codec.encode(value.value)
			if err != nil {
				return fmt.Errorf("orm: encode parameter %d: %w", i+1, err)
			}
		}
	}
	if encoded != nil {
		args = encoded
	}
	op := "select"
	if stmt.Write {
		op = "raw"
	}
	return d.run(ctx, stmt.table, op, stmt.Write, stmt.Write && d.tx == nil, func(ctx context.Context, d DB, e *Event) error {
		return fn(ctx, d, e, args)
	})
}

// Exec runs a generated mutation on the writer or the caller's transaction.
func (stmt SQLStatement) Exec(ctx context.Context, args ...any) (int64, error) {
	stmt.Write = true
	var n int64
	err := stmt.run(ctx, args, func(ctx context.Context, d DB, e *Event, args []any) error {
		res, err := d.execSQL(ctx, d.conn().ExecContext, stmt.Text, args...)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		e.Rows = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// namedSelect keeps scan failures inside the statement's transaction.
func (stmt *SQLStatement) namedSelect(ctx context.Context, args []any, scan func(context.Context, DB, *statementRows, *Event) error) error {
	return stmt.run(ctx, args, func(ctx context.Context, d DB, e *Event, args []any) error {
		rows, err := d.querySQL(ctx, d.conn(), stmt.Text, args...)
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
		if err := rows.Err(); err != nil {
			return err
		}
		if stmt.One && e.Rows == 0 {
			return sql.ErrNoRows
		}
		return ctx.Err()
	})
}

// Models reads a complete model in mapping order using its existing codecs.
func (stmt SQLStatement) Models[T any](ctx context.Context, q Query[T], args ...any) ([]T, error) {
	stmt = stmt.Bind(q)
	var result []T
	err := stmt.namedSelect(ctx, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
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
			if stmt.One {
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

// Projection scans the destinations bound by the generated method for each result.
func (stmt *SQLStatement) Projection[R any](ctx context.Context, size int, bind func(*R, *SQLRow), args ...any) ([]R, error) {
	var result []R
	err := stmt.namedSelect(ctx, args, func(ctx context.Context, d DB, rows *statementRows, e *Event) error {
		r := SQLRow{config: d.cfg, dest: make([]any, 0, size)}
		result = make([]R, 0)
		for rows.Next() {
			var zero R
			result = append(result, zero)
			r.dest = r.dest[:0]
			r.finish = r.finish[:0]
			bind(&result[len(result)-1], &r)
			if r.err != nil {
				return r.err
			}
			// A projection callback may choose different destinations on each row.
			var binary binaryColumns
			binary.bind(r.dest)
			if err := binary.scanMapped(rows, r.dest); err != nil {
				return err
			}
			for _, finish := range r.finish {
				if err := finish(); err != nil {
					return err
				}
			}
			e.Rows++
			if stmt.One {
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

// First preserves the same empty-result behavior as First and sqlc :one.
func (SQLStatement) First[R any](rows []R, err error) (R, error) { return firstRow(rows, err) }
