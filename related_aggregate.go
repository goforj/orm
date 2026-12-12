package orm

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RelatedCount counts matching children for every key in the selected root page.
func RelatedCount[M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K]) (map[K]int64, error) {
	return relatedAggregate[int64](ctx, source.reader(), path, "COUNT", "")
}

// RelatedExists reports whether each root in the selected page has a matching child.
func RelatedExists[M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K]) (map[K]bool, error) {
	return relatedAggregate[bool](ctx, source.reader(), path, "EXISTS", "")
}

// RelatedSum sums child values for each root in the selected page.
// Use a nullable result type for empty or all-NULL groups.
func RelatedSum[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K], column string) (map[K]T, error) {
	return relatedAggregate[T](ctx, source.reader(), path, "SUM", column)
}

// RelatedAvg reads the average child value for each root in the selected page.
// Use a nullable result type for empty or all-NULL groups.
func RelatedAvg[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K], column string) (map[K]T, error) {
	return relatedAggregate[T](ctx, source.reader(), path, "AVG", column)
}

// RelatedMin reads the minimum child value for each root in the selected page.
// Use a nullable result type for empty or all-NULL groups.
func RelatedMin[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K], column string) (map[K]T, error) {
	return relatedAggregate[T](ctx, source.reader(), path, "MIN", column)
}

// RelatedMax reads the maximum child value for each root in the selected page.
// Use a nullable result type for empty or all-NULL groups.
func RelatedMax[T, M any, K comparable](ctx context.Context, source projectionSource[M, K], path Load[M, K], column string) (map[K]T, error) {
	return relatedAggregate[T](ctx, source.reader(), path, "MAX", column)
}

// relatedAggregate keeps the root window intact and projects only identity and one scalar.
func relatedAggregate[T, M any, K comparable](ctx context.Context, q Reader[M, K], path Load[M, K], function, column string) (map[K]T, error) {
	db, err := q.projectionDB(ctx)
	if err != nil {
		return nil, err
	}
	scalar, err := relatedScalar(q, path, function, column)
	if err != nil {
		return nil, err
	}
	db, err = ordered(q.page(db), q.layout, q.key.name, q.order)
	if err != nil {
		return nil, err
	}
	return readKeyed[T](db, q, scalar)
}

// relatedScalar shares relationship filters and target visibility between maps and projected rows.
func relatedScalar[M any, K comparable](q Reader[M, K], path Load[M, K], function, column string) (clause.Expression, error) {
	if path == nil {
		return nil, errors.New("orm: expected a relationship on this model")
	}
	if column == "" && function != "COUNT" && function != "EXISTS" {
		return nil, errors.New("orm: expected a related aggregate column")
	}
	related, err := matchingRows(q.layout.db, q.layout, path(Table[M, K]{Reader: q}), column)
	if err != nil {
		return nil, err
	}
	scalar := clause.Expr{SQL: "(?)"}
	rows := related.rows
	switch function {
	case "EXISTS":
		scalar.SQL = "EXISTS (?)"
		rows = rows.Select("1")
	case "COUNT":
		rows = rows.Select("COUNT(*)")
	default:
		rows = rows.Select(function+"(?)", clause.Column{Name: related.value})
	}
	scalar.Vars = []any{rows}
	return scalar, nil
}

// readKeyed reuses a single model for the key codecs, including composite and renamed keys.
func readKeyed[T, M any, K comparable](db *gorm.DB, q Reader[M, K], scalar clause.Expression) (map[K]T, error) {
	var root M
	keys := q.layout.tieBreakers(q.key.name)
	columns := make([]clause.Column, len(keys))
	dest := make([]any, len(keys)+1)
	for i, name := range keys {
		columns[i] = clause.Column{Name: name}
		for _, c := range q.layout.cols {
			if c.name == name {
				dest[i] = c.dest(&root)
				break
			}
		}
	}
	selection := clause.CommaExpression{Exprs: []clause.Expression{clause.Select{Columns: columns}, scalar}}
	rows, err := db.Clauses(clause.Select{Expression: selection}).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[K]T)
	for rows.Next() {
		var value T
		dest[len(keys)] = scanDestination(&value)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		result[*q.key.ref(&root)] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
