package orm

import (
	"context"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UpdateEach applies a different typed update to each matching primary key in one transaction.
// Missing or filtered keys are skipped. The result is the driver's affected-row count.
// Use one canonical key per database row. Map iteration does not define a write order.
func UpdateEach[M any, K comparable, T Changes[M]](ctx context.Context, source modelSource[M, K], changes map[K]T) (int64, error) {
	t := source.tableHandle()
	if err := t.checkWriteOptions("update"); err != nil {
		return 0, err
	}
	if len(changes) == 0 {
		_, err := t.rootFilter(ctx)
		return 0, err
	}
	db, err := t.layout.source(ctx)
	if err != nil {
		return 0, err
	}
	var total int64
	err = atomicWrite(ctx, db, func(tx *gorm.DB) error {
		// Each assignment binds a full key and a value. WHERE repeats the key.
		width := len(t.layout.tieBreakers(t.key.name))
		size := min(len(changes), batchSize(width+(width+1)*len(t.layout.cols)))
		keys := make([]any, 0, size)
		cases := make(map[string][]any)
		remaining := len(changes)
		for id, change := range changes {
			values, err := t.updateValues(change)
			if err != nil {
				return err
			}
			// A scalar CASE compares one column. Composite keys need a full condition per arm.
			match := any(id)
			keys = append(keys, match)
			if t.layout.compound != nil {
				match = t.key.Eq(id).expr
			}
			for name, value := range values {
				args := cases[name]
				if args == nil {
					// Optional update groups can leave most keys out of this column.
					args = make([]any, 0, min(size, 32)*2+2)
					if t.key.name != "" {
						args = append(args, clause.Column{Name: t.key.name})
					}
				}
				cases[name] = append(args, match, value)
			}
			remaining--
			if len(keys) < size && remaining > 0 {
				continue
			}
			stmt, err := filteredTable(ctx, tx, t.layout, t.predicates)
			if err != nil {
				return err
			}
			result := stmt.Where(t.key.in(keys).expr).Updates(caseAssignments(cases, t.key.name))
			if result.Error != nil {
				return result.Error
			}
			total += result.RowsAffected
			keys = keys[:0]
			clear(cases)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// caseAssignments retains the column's SQL type even when every new value is NULL.
func caseAssignments(cases map[string][]any, key string) map[string]any {
	assignments := make(map[string]any, len(cases))
	prefix := "CASE "
	if key != "" {
		prefix = "CASE ? "
	}
	for name, args := range cases {
		// The optional leading column does not count toward the key/value pairs.
		assignments[name] = clause.Expr{
			SQL:  prefix + strings.Repeat("WHEN ? THEN ? ", len(args)/2) + "ELSE ? END",
			Vars: append(args, clause.Column{Name: name}),
		}
	}
	return assignments
}
