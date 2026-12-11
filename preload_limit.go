package orm

import (
	"context"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// limited distinguishes an explicit reset from an active per-owner cap.
func (s loadScope) limited() bool {
	return s.limit != nil && *s.limit >= 0
}

// ranked filters row numbers outside the window so the database only returns selected siblings.
func (t *layout[M]) ranked(db, source *gorm.DB, owner clause.Column, order clause.OrderBy, limit int) *gorm.DB {
	cols := t.columns()
	rank := clause.Column{Name: "orm_row_number"}
	for slices.ContainsFunc(cols, func(c clause.Column) bool { return strings.EqualFold(c.Name, rank.Name) }) {
		rank.Name += "_"
	}
	inner := slices.Clone(cols)
	for i := range inner {
		inner[i].Table = owner.Table
	}
	window := clause.Expr{SQL: "ROW_NUMBER() OVER (PARTITION BY ? ?) AS ?", Vars: []any{owner, order, rank}}
	source = source.Clauses(clause.Select{Expression: clause.CommaExpression{Exprs: []clause.Expression{clause.Select{Columns: inner}, window}}})
	return db.Table("(?) AS orm_ranked", source).Clauses(clause.Select{Columns: cols}).
		Where(clause.Lte{Column: rank, Value: limit}).Order(clause.OrderByColumn{Column: rank})
}

// readLimited ranks after applying ownership, visibility and caller filters.
func readLimited[M any, K comparable](ctx context.Context, db *gorm.DB, owner Column[M, K], filters []Predicate[M], rows []M, scope loadScope) ([]M, error) {
	t := owner.table
	order, err := t.mappedOrder(t.defaultOrder(), scope.order)
	if err != nil {
		return nil, err
	}
	source, err := filteredTable(ctx, db, t, filters)
	if err != nil {
		return nil, err
	}
	query := t.ranked(db.WithContext(ctx), source, clause.Column{Name: owner.name}, order, *scope.limit)
	return t.scanInto(query, rows)
}

// limitedLinks ranks pivot rows by their matching targets before loading the selected records.
// Filtering targets in a separate subquery keeps unqualified scope columns unambiguous.
func limitedLinks[A, B, J any, AK, BK Key](ctx context.Context, db *gorm.DB, parents []A, out *Many[A, B, AK], from Column[J, AK], to Column[J, BK], target Column[B, BK], scope loadScope) (map[AK][]J, error) {
	alias := "orm_links"
	var order clause.OrderBy
	if len(scope.order) == 0 {
		order.Columns = from.table.stableOrder(from.table.defaultOrder(), nil)
	} else {
		alias = "orm_targets"
		terms, err := target.table.mappedOrder(target.name, slices.Clone(scope.order))
		if err != nil {
			return nil, err
		}
		order = terms
	}
	for i := range order.Columns {
		order.Columns[i].Column.Table = alias
	}
	targets, err := filteredTable(ctx, db, target.table, scopePredicates(db, target.table, scope))
	if err != nil {
		return nil, err
	}
	// Keep the target subquery narrow even when the model stores large payloads.
	columns := []clause.Column{{Name: target.name}}
	for _, term := range scope.order {
		if !slices.Contains(columns, term.Column) {
			columns = append(columns, term.Column)
		}
	}
	targets = targets.Clauses(clause.Select{Columns: columns})
	join := "JOIN (?) AS orm_targets ON ? = ?"
	if len(scope.where) == 0 && !target.table.hidesDeleted(db) {
		// Retain dangling links for the ordinary missing-target check.
		join = "LEFT " + join
	}
	groups := make(map[AK][]J)
	seen := make(map[AK]bool)
	keys := make([]AK, 0, len(parents))
	for i := range parents {
		key := *out.key.ref(&parents[i])
		if !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	for batch := range slices.Chunk(keys, 256) {
		links := from.table.active(db.WithContext(ctx).Table(from.table.name)).Where(pivotFilter(from.name, batch))
		source := db.WithContext(ctx).Table("(?) AS orm_links", links).
			Joins(join, targets, clause.Column{Table: "orm_targets", Name: target.name}, clause.Column{Table: "orm_links", Name: to.name})
		query := from.table.ranked(db.WithContext(ctx), source, clause.Column{Table: "orm_links", Name: from.name}, order, *scope.limit)
		rows, err := from.table.scanInto(query, nil)
		if err != nil {
			return nil, err
		}
		groupRows(groups, rows, from)
	}
	return groups, nil
}
