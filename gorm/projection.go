package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// projectionSource accepts generated queries and their shared reader.
type projectionSource[M any, K comparable] interface{ reader() Reader[M, K] }

// reader exposes the root selection to result-typed operations.
func (q Reader[M, K]) reader() Reader[M, K] { return q }

// Project reads the mapped columns named by the exported fields of a result struct.
func Project[T, M any, K comparable](ctx context.Context, source projectionSource[M, K]) ([]T, error) {
	return ProjectWith[T](ctx, source)
}

// ProjectWith selects root columns and relationship aggregates into one result struct per row.
// Name each aggregate destination by its exported Go field. Root columns cannot be replaced.
func ProjectWith[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], aggregates ...Aggregate[Table[M, K], M]) ([]T, error) {
	q := source.reader()
	if reflect.TypeFor[T]().Kind() != reflect.Struct {
		return nil, errors.New("orm: Project requires a struct result")
	}
	db, err := q.projectionDB(ctx)
	if err != nil {
		return nil, err
	}
	stmt := gorm.Statement{DB: db}
	if err := stmt.Parse(new(T)); err != nil {
		return nil, err
	}
	if len(stmt.Schema.Relationships.Relations) > 0 {
		return nil, errors.New("orm: projection result must contain only scalar columns")
	}
	fields := projectionFields(stmt.Schema)
	if len(fields) == 0 {
		return nil, errors.New("orm: projection has no columns")
	}
	selection, err := projectionSelect(q, fields, aggregates)
	if err != nil {
		return nil, err
	}
	db, err = ordered(q.page(db), q.layout, q.key.name, q.order)
	if err != nil {
		return nil, err
	}
	query := db.Clauses(selection)
	dest := make([]any, len(fields))
	return scanRows(query, []T{}, func(rows *sql.Rows, row *T) error {
		value := reflect.ValueOf(row).Elem()
		for i, field := range fields {
			dest[i] = scanDestination(field.ReflectValueOf(ctx, value).Addr().Interface())
		}
		return rows.Scan(dest...)
	})
}

// projectionSelect keeps plain projections on the existing column-only path.
func projectionSelect[M any, K comparable](q Reader[M, K], fields []*schema.Field, aggregates []Aggregate[Table[M, K], M]) (clause.Select, error) {
	columns := make([]clause.Column, len(fields))
	var exprs []clause.Expression
	if len(aggregates) > 0 {
		exprs = make([]clause.Expression, len(fields))
		for _, agg := range aggregates {
			i := slices.IndexFunc(fields, func(f *schema.Field) bool { return f.Name == agg.field })
			if i < 0 {
				return clause.Select{}, fmt.Errorf("orm: unknown aggregate field %q", agg.field)
			}
			if exprs[i] != nil || q.layout.hasColumn(fields[i].DBName) {
				return clause.Select{}, fmt.Errorf("orm: aggregate field %q already selected", agg.field)
			}
			scalar, err := relatedScalar(q, agg.path, agg.function, agg.column)
			if err != nil {
				return clause.Select{}, err
			}
			exprs[i] = scalar
		}
	}
	for i, field := range fields {
		if exprs != nil && exprs[i] != nil {
			continue
		}
		name := field.DBName
		if !q.layout.hasColumn(name) {
			return clause.Select{}, fmt.Errorf("orm: unknown projection column %q", name)
		}
		columns[i] = clause.Column{Name: name}
		if exprs != nil {
			exprs[i] = clause.Select{Columns: columns[i : i+1]}
		}
	}
	if exprs != nil {
		return clause.Select{Expression: clause.CommaExpression{Exprs: exprs}}, nil
	}
	return clause.Select{Columns: columns}, nil
}

// projectionFields reuses GORM's field order when every field maps to a distinct column.
// Ignored or shadowed fields require resolving the winning field for each database name.
func projectionFields(s *schema.Schema) []*schema.Field {
	if len(s.Fields) == len(s.DBNames) {
		return s.Fields
	}
	fields := make([]*schema.Field, len(s.DBNames))
	for i, name := range s.DBNames {
		fields[i] = s.FieldsByDBName[name]
	}
	return fields
}

// Values reads a single mapped column in the requested page order.
func Values[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) ([]T, error) {
	return scalarPage[T](ctx, source.reader(), column, false)
}

// Value reads the first selected value. A nullable result type preserves SQL NULL.
func Value[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) (T, error) {
	q := source.reader()
	if q.limit == nil || *q.limit != 0 {
		q = q.Limit(1)
	}
	return firstRow(scalarPage[T](ctx, q, column, false))
}

// DistinctValues reads each distinct value once, ordered by the selected column before pagination.
func DistinctValues[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) ([]T, error) {
	return scalarPage[T](ctx, source.reader(), column, true)
}

// projectionDB prevents selected relationships from being silently discarded by a projection.
func (q Reader[M, K]) projectionDB(ctx context.Context) (*gorm.DB, error) {
	if len(q.includes) > 0 {
		return nil, errors.New("orm: projections cannot load relationships")
	}
	return q.rootFilter(ctx)
}

// scalarPage scans directly into T so database/sql preserves nullable and Scanner types.
func scalarPage[T, M any, K comparable](ctx context.Context, q Reader[M, K], column string, distinct bool) ([]T, error) {
	if !q.layout.hasColumn(column) {
		return nil, fmt.Errorf("orm: unknown projection column %q", column)
	}
	db, err := q.projectionDB(ctx)
	if err != nil {
		return nil, err
	}
	key := q.key.name
	if distinct {
		key = column
		for _, o := range q.order {
			if o.Column.Name != column {
				return nil, errors.New("orm: distinct values require ordering by the selected column")
			}
		}
	}
	db, err = ordered(q.page(db), q.layout, key, q.order)
	if err != nil {
		return nil, err
	}
	query := db.Clauses(clause.Select{Distinct: distinct, Columns: []clause.Column{{Name: column}}})
	return scanRows(query, []T{}, func(rows *sql.Rows, row *T) error {
		return rows.Scan(scanDestination(row))
	})
}

// Sum reads the sum of a mapped column over matching roots before pagination.
// Use a nullable result type when the filtered set can be empty or entirely NULL.
func Sum[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) (T, error) {
	return aggregate[T](ctx, source.reader(), "SUM", column)
}

// Avg reads the average of a mapped column over matching roots before pagination.
// Use a nullable result type when the filtered set can be empty or entirely NULL.
func Avg[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) (T, error) {
	return aggregate[T](ctx, source.reader(), "AVG", column)
}

// Min reads the minimum of a mapped column over matching roots before pagination.
// Use a nullable result type when the filtered set can be empty or entirely NULL.
func Min[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) (T, error) {
	return aggregate[T](ctx, source.reader(), "MIN", column)
}

// Max reads the maximum of a mapped column over matching roots before pagination.
// Use a nullable result type when the filtered set can be empty or entirely NULL.
func Max[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], column string) (T, error) {
	return aggregate[T](ctx, source.reader(), "MAX", column)
}

// aggregate binds the selected column as an identifier and scans SQL NULL through database/sql.
func aggregate[T, M any, K comparable](ctx context.Context, q Reader[M, K], function, column string) (T, error) {
	var result T
	if !q.layout.hasColumn(column) {
		return result, fmt.Errorf("orm: unknown aggregate column %q", column)
	}
	db, err := q.projectionDB(ctx)
	if err != nil {
		return result, err
	}
	rows, err := db.Select(function+"(?)", clause.Column{Name: column}).Rows()
	if err != nil {
		return result, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return result, err
		}
		return result, gorm.ErrRecordNotFound
	}
	err = rows.Scan(scanDestination(&result))
	return result, err
}
