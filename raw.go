package orm

import (
	"context"
	"fmt"
	"reflect"
	"strings"
)

// RawAs runs trusted SQL on an unscoped writer and returns one struct per row.
// Use the driver's placeholders and pass values separately. Each column label
// must match one exported field of R, ignoring case and underscores. Use SQL
// aliases for expressions and repeated names. Fields tagged db:"-" are ignored.
// Return errors to the transaction owner for rollback. To recover from a
// failure inside a transaction, wrap the call in a nested Transaction.
// Like Raw, RawAs rejects policies, table routing, resolvers and shard sessions.
func (d DB) RawAs[R any](ctx context.Context, text string, args ...any) ([]R, error) {
	typ := reflect.TypeFor[R]()
	if typ.Kind() != reflect.Struct {
		return nil, fmt.Errorf("RawAs requires a struct, got %s", typ)
	}
	var result []R
	err := d.raw(ctx, text, args, func(rows *statementRows, e *Event) error {
		columns, err := rows.Columns()
		if err != nil {
			return err
		}
		indexes, err := rawLayout(typ, columns)
		if err != nil {
			return err
		}
		dest := make([]any, len(columns))
		var binary binaryColumns
		result = make([]R, 0)
		for rows.Next() {
			var zero R
			result = append(result, zero)
			bindReport(reflect.ValueOf(&result[len(result)-1]).Elem(), indexes, dest)
			binary.bind(dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			e.Rows++
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// rawLayout checks both directions even on an empty result. A renamed alias
// must never silently leave a field at its zero value.
func rawLayout(typ reflect.Type, columns []string) ([]int, error) {
	indexes := make([]int, len(columns))
	for i := range indexes {
		indexes[i] = -1
	}
	for i := range typ.NumField() {
		field := typ.Field(i)
		if !reportField(field) {
			continue
		}
		name := strings.ReplaceAll(field.Name, "_", "")
		found := false
		for j, column := range columns {
			if !reportColumn(name, column) {
				continue
			}
			if found || indexes[j] >= 0 {
				return nil, fmt.Errorf("ambiguous column %q for %s.%s, use distinct SQL aliases and field names", column, typ, field.Name)
			}
			indexes[j] = i
			found = true
		}
		if !found {
			return nil, fmt.Errorf("missing column for %s.%s", typ, field.Name)
		}
	}
	for j, index := range indexes {
		if index < 0 {
			return nil, fmt.Errorf("no matching field in %s for column %q", typ, columns[j])
		}
	}
	return indexes, nil
}
