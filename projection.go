package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// projectionSource accepts generated queries and their shared reader.
type projectionSource[M any, K comparable] interface{ reader() Reader[M, K] }

// reader exposes the root selection to result-typed operations.
func (q Reader[M, K]) reader() Reader[M, K] { return q }

// Project reads the mapped columns named by the exported fields of a result struct.
func Project[T, M any, K comparable](ctx context.Context, source projectionSource[M, K]) ([]T, error) {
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
	names := stmt.Schema.DBNames
	columns := make([]clause.Column, len(names))
	if len(columns) == 0 {
		return nil, errors.New("orm: projection has no columns")
	}
	for i, name := range names {
		columns[i] = clause.Column{Name: name}
		if !q.layout.hasColumn(name) {
			return nil, fmt.Errorf("orm: unknown projection column %q", name)
		}
	}
	db, err = ordered(q.page(db), q.layout, q.key.name, q.order)
	if err != nil {
		return nil, err
	}
	rows, err := db.Clauses(clause.Select{Columns: columns}).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	dest := make([]any, len(names))
	for rows.Next() {
		var zero T
		result = append(result, zero)
		value := reflect.ValueOf(&result[len(result)-1]).Elem()
		for i, name := range names {
			dest[i] = scanDestination(stmt.Schema.FieldsByDBName[name].ReflectValueOf(ctx, value).Addr().Interface())
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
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
	rows, err := db.Clauses(clause.Select{Distinct: distinct, Columns: []clause.Column{{Name: column}}}).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		var zero T
		result = append(result, zero)
		if err := rows.Scan(scanDestination(&result[len(result)-1])); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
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
