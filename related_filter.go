package orm

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// relationLink records the scalar keys already known to each generated loader.
type relationLink struct {
	local, remote             string
	ownerFilter, targetFilter clause.Expression
	pivot                     *pivotLink
}

// pivotLink keeps association membership inside the correlated subquery.
type pivotLink struct {
	table, from, to, deleted string
}

// WhereHas selects roots with at least one matching related row.
// Nested selectors constrain the same child. Loading remains explicit through With.
func (q Query[M, K, Q]) WhereHas(path Load[M, K]) Q {
	return q.WhereHasAtLeast(path, 1)
}

// WhereMissing selects roots with no matching related row, including nullable references.
func (q Query[M, K, Q]) WhereMissing(path Load[M, K]) Q {
	return q.related(path, 0)
}

// WhereHasAtLeast requires a positive number of matching immediate children.
func (q Query[M, K, Q]) WhereHasAtLeast(path Load[M, K], minimum int) Q {
	if minimum < 1 {
		q.Reader = q.Reader.Where(Predicate[M]{owner: q.layout, err: errors.New("orm: relationship minimum must be positive")})
		return q.wrap(q)
	}
	return q.related(path, minimum)
}

// related keeps invalid paths in the predicate list so a failed scope can never broaden a write.
func (q Query[M, K, Q]) related(path Load[M, K], minimum int) Q {
	var edge Relation[M]
	if path != nil {
		edge = path(q.Table)
	}
	expr, err := relatedCondition(q.layout.db, q.layout, edge, minimum)
	q.Reader = q.Reader.Where(Predicate[M]{owner: q.layout, expr: expr, err: err})
	return q.wrap(q)
}

// filterPath is implemented only by paths with queryable model metadata.
type filterPath interface {
	relatedRows(*gorm.DB) (*gorm.DB, error)
}

// relatedCondition keeps matching rows out of the outer FROM so paging and counts retain root cardinality.
func relatedCondition[M any](db *gorm.DB, owner *layout[M], edge Relation[M], minimum int) (clause.Expression, error) {
	path, ok := edge.(filterPath)
	if !ok || edge.owner() != owner {
		return nil, errors.New("orm: expected a relationship on this model")
	}
	rows, err := path.relatedRows(db)
	if err != nil {
		return nil, err
	}
	switch minimum {
	case 0:
		return clause.Expr{SQL: "NOT EXISTS (?)", Vars: []any{rows.Select("1")}}, nil
	case 1:
		return clause.Expr{SQL: "EXISTS (?)", Vars: []any{rows.Select("1")}}, nil
	default:
		return clause.Expr{SQL: "(?) >= ?", Vars: []any{rows.Select("COUNT(*)"), minimum}}, nil
	}
}

// relationTable starts an independent subquery without inheriting filters from the outer statement.
func relationTable(db *gorm.DB, name, deleted string) *gorm.DB {
	query := db.Session(&gorm.Session{NewDB: true}).Table(name)
	if deleted != "" && !db.Statement.Unscoped {
		query = query.Where(clause.Eq{Column: clause.Column{Name: deleted}, Value: nil})
	}
	return query
}

// relatedRows filters the target inside a derived table before correlating it to the outer owner.
// This separates repeated names in self-references and keeps user conditions on the target table.
func (p preloadPath[P, C, Q]) relatedRows(db *gorm.DB) (*gorm.DB, error) {
	if p.scope.limited() || len(p.scope.order) > 0 {
		return nil, errors.New("orm: relationship filters accept Where and nested paths; apply order and limit when loading")
	}
	child, edge := p.bind()
	mapped, ok := edge.(interface{ plan() *slot[P, C] })
	target, bound := any(child).(interface{ queryLayout() *layout[C] })
	if !ok || !bound || mapped.plan().link.remote == "" {
		return nil, errors.New("orm: missing relationship metadata for " + p.field + "; run ormgen sync")
	}
	link := mapped.plan().link
	t := target.queryLayout()
	eligible := relationTable(db, t.name, t.deleted)
	if link.targetFilter != nil {
		eligible = eligible.Where(link.targetFilter)
	}
	for _, pred := range scopePredicates(db, t, p.scope) {
		eligible = eligible.Where(pred.expr)
	}
	for _, path := range p.children {
		if path == nil {
			return nil, errors.New("orm: nil nested relationship filter")
		}
		condition, err := relatedCondition(db, t, path(child), 1)
		if err != nil {
			return nil, err
		}
		eligible = eligible.Where(condition)
	}
	eligible = eligible.Clauses(clause.Select{Columns: []clause.Column{{Name: link.remote}}})
	if pivot := link.pivot; pivot != nil {
		eligible = relationTable(db, pivot.table, pivot.deleted).
			Where("? IN (?)", clause.Column{Name: pivot.to}, eligible).
			Clauses(clause.Select{Columns: []clause.Column{{Name: pivot.from}}})
		link.remote = pivot.from
	}
	alias := "orm_related"
	if strings.EqualFold(p.table.name, alias) {
		alias += "_"
	}
	rows := db.Session(&gorm.Session{NewDB: true}).Table("(?) AS "+alias, eligible).
		Where(clause.Eq{Column: clause.Column{Table: alias, Name: link.remote}, Value: clause.Column{Table: p.table.name, Name: link.local}})
	if link.ownerFilter != nil {
		rows = rows.Where(link.ownerFilter)
	}
	return rows, nil
}
