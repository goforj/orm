package orm

import (
	"context"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// compoundKey describes a generated Go key and its SQL columns in catalog order.
type compoundKey struct {
	columns []string
	values  func(any) []any
}

// CompositeModel binds a model whose assigned identity consists of multiple scalar fields.
func CompositeModel[M any, K comparable](db *gorm.DB, table string, key func(*M) K, values func(K) []any, columns ...string) Table[M, K] {
	if len(columns) < 2 {
		panic("orm: composite keys require at least two columns")
	}
	for i, name := range columns {
		if name == "" || slices.Contains(columns[:i], name) {
			panic("orm: composite key columns must be distinct and nonempty")
		}
	}
	parts := &compoundKey{
		columns: slices.Clone(columns),
		values: func(k any) []any {
			result := values(k.(K))
			if len(result) != len(columns) {
				panic("orm: composite key value count differs from columns")
			}
			return result
		},
	}
	mapping := &layout[M]{
		db:       db,
		name:     table,
		source:   func(ctx context.Context) (*gorm.DB, error) { return db, ctx.Err() },
		compound: parts,
	}
	identity := Column[M, K]{table: mapping, ref: func(row *M) *K { id := key(row); return &id }}
	return Table[M, K]{Reader[M, K]{layout: mapping, key: identity}}
}

// predicate compares every component so two records may safely share a partial key.
func (k *compoundKey) predicate(v any) clause.Expression {
	values := k.values(v)
	terms := make([]clause.Expression, len(values))
	for i, name := range k.columns {
		terms[i] = clause.Eq{Column: clause.Column{Name: name}, Value: values[i]}
	}
	return clause.And(terms...)
}

// primaryColumn identifies immutable identity fields.
func (q Reader[M, K]) primaryColumn(name string) bool {
	if q.layout.compound != nil {
		return slices.Contains(q.layout.compound.columns, name)
	}
	return q.key.name == name
}

// includeKey restores all assigned identity fields for an insert.
func (t Table[M, K]) includeKey(values map[string]any, row *M) {
	if k := t.layout.compound; k != nil {
		parts := k.values(*t.key.ref(row))
		for i, name := range k.columns {
			values[name] = parts[i]
		}
		return
	}
	values[t.key.name] = *t.key.ref(row)
}

// tieBreakers preserves an explicit scalar ordering or expands a composite identity.
func (t *layout[M]) tieBreakers(key string) []string {
	if key == "" && t.compound != nil {
		return t.compound.columns
	}
	return []string{key}
}

// defaultOrder selects stable identity ordering for batched association reads.
func (t *layout[M]) defaultOrder() string {
	if t.compound != nil {
		return ""
	}
	return t.cols[0].name
}
