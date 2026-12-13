package orm

import (
	"context"
	"errors"
	"maps"
	"slices"
)

// delta keeps unvalidated arithmetic out of ordinary scalar arguments.
type delta struct{ value int64 }

// Delta requests an atomic signed addition to a mapped numeric column.
// Use it as an assignment value in Updates, UpdateByID, or UpdateColumn.
func Delta(value int64) delta { return delta{value} }

// Updates applies explicit values, including zero and nil, to a caller-filtered set.
// Keys are mapped database column names. Delta values add to numeric columns.
// Counts follow driver RowsAffected semantics, including unchanged rows on MySQL.
func (q Query[T]) Updates(ctx context.Context, values map[string]any) (int64, error) {
	cols, args, err := updateAssignments(values)
	if err != nil {
		return 0, err
	}
	return q.modify(ctx, "update", cols, args)
}

// updateAssignments sorts dynamic columns for statement reuse without mutating the input.
func updateAssignments(values map[string]any) ([]string, []any, error) {
	if len(values) == 0 {
		return nil, nil, errors.New("missing assignments")
	}
	cols := slices.AppendSeq(make([]string, 0, len(values)), maps.Keys(values))
	slices.Sort(cols)
	args := make([]any, len(cols))
	for i, col := range cols {
		args[i] = values[col]
	}
	return cols, args, nil
}
