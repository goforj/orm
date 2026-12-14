package orm

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
)

// Join returns matching model pairs without requiring separate projection types.
// Both queries retain their filters and visibility rules. As with JoinAs, loads and paging are invalid.
func (left Query[L]) Join[R, V any](ctx context.Context, local comparableColumn[L, V], right querySource[R], foreign comparableColumn[R, V]) ([]Joined[L, R], error) {
	if missingInput(right) {
		return nil, errColumn
	}
	r := right.queryHandle()
	return joinModels(ctx, left, columnName(left.model, local), r, columnName(r.model, foreign))
}

// InnerJoinAs pairs projected rows on two keys with matching Go value types.
// Each filtered source keeps its own visibility rules.
func (left Query[L]) InnerJoinAs[A, B, R, V any](ctx context.Context, local comparableColumn[L, V], right querySource[R], foreign comparableColumn[R, V]) ([]Joined[A, B], error) {
	if missingInput(right) {
		return nil, errColumn
	}
	l, r := left, right.queryHandle()
	return JoinAs[A, B](ctx, l, columnName(l.model, local), r, columnName(r.model, foreign))
}

// LeftJoinAs selects report pairs in one statement, retaining visible left rows
// with no visible right match. Each match repeats the left report; an unmatched
// row has SQL NULL in every right field. Both sources retain their policy and
// soft-delete scopes and must have no ordering, limits, offsets, locks or loads.
// Reports follow ProjectWith's column rules and do not run model callbacks.
// Every exported right field must be a pointer, a byte slice, or implement
// sql.Scanner through its address. Scanner implementations must accept nil.
// Include a non-null right key as a nullable field to distinguish a missing row
// from a matching row whose selected values are all NULL. Result order is unspecified.
func (left Query[L]) LeftJoinAs[A, B, R, V any](ctx context.Context, local comparableColumn[L, V], right querySource[R], foreign comparableColumn[R, V]) ([]Joined[A, B], error) {
	if missingInput(right) {
		return nil, errColumn
	}
	l, r := left, right.queryHandle()
	a, err := reportFields[A](l, nil)
	if err != nil {
		return nil, err
	}
	b, err := reportFields[B](r, nil)
	if err != nil {
		return nil, err
	}
	if err := nullableReport[B](); err != nil {
		return nil, err
	}
	return joinRows(ctx, l, columnName(l.model, local), r, columnName(r.model, foreign), a, b, true)
}

// nullableReport rejects destinations that cannot represent an unmatched right row.
func nullableReport[R any]() error {
	typ := reflect.TypeFor[R]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Type.Kind() == reflect.Pointer || reflect.PointerTo(f.Type).Implements(reflect.TypeFor[sql.Scanner]()) || f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.Uint8 {
			continue
		}
		return fmt.Errorf("left join right field %q must accept SQL NULL", f.Name)
	}
	return nil
}
