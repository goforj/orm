package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"time"
)

// DeletedAt identifies a nullable deletion timestamp during generation.
type DeletedAt = *time.Time

// Constraint restricts the rows an application can see or write. Value follows
// the same encoding rules as Where. A nil value fails closed.
type Constraint struct {
	Column string
	Value  any
}

// Policy returns mandatory equality predicates for each logical table on the current shard.
// Return an error for an unknown table, missing tenant or invalid route.
type Policy func(context.Context, Route) ([]Constraint, error)

// ErrScope identifies attempts to move a record across a visibility boundary.
var ErrScope = errors.New("orm: row violates scope")

// nullValue recognizes typed nil binary parameters after driver conversion.
func nullValue(v driver.Value) bool {
	b, ok := v.([]byte)
	return v == nil || ok && b == nil
}

// validateMapping checks storage declarations before both builder and generated SQL reads.
func validateMapping[T any](q *Query[T], cfg *Config) error {
	if q.model == nil {
		return errors.New("orm: missing model")
	}
	if !q.model.storageChecked {
		if _, declared := any((*T)(nil)).(interface{ Fields(Fields) }); declared {
			return errors.New("orm: missing or stale field storage mapping, run ormgen sync")
		}
	}
	if len(q.model.Storage) > 0 {
		if err := q.model.validateStorage(cfg, q.appendOnly); err != nil {
			return err
		}
	}
	return nil
}

// secureQuery adds policy constraints independently of caller predicates.
func secureQuery[T any](ctx context.Context, q Query[T], d DB, write bool) (Query[T], error) {
	err := secureLocalQuery(ctx, &q, d, write)
	return q, err
}

// secureLocalQuery applies mandatory constraints to an execution-local query copy.
func secureLocalQuery[T any](ctx context.Context, q *Query[T], d DB, write bool) error {
	q.db = d
	if err := validateMapping(q, d.cfg); err != nil {
		return err
	}
	if d.cfg.Policy != nil {
		rules, err := d.cfg.Policy(ctx, Route{q.model.Name, d.shard, write})
		if err != nil {
			return err
		}
		q.rules = slices.Clone(rules)
		for i, r := range q.rules {
			val, err := driver.DefaultParameterConverter.ConvertValue(scannedArgument(r.Value))
			if err != nil || nullValue(val) || q.model.transformed(r.Column) || !slices.Contains(q.model.Columns, r.Column) {
				return ErrScope
			}
			if buf, ok := val.([]byte); ok {
				val = slices.Clone(buf)
			}
			q.rules[i].Value = val
			*q = addFilter(*q, predicate{column: r.Column, op: "= ?", args: []any{val}})
		}
	}
	if col := q.model.Deleted; col != "" {
		predicate := col + " IS NULL"
		if q.deletedOnly {
			predicate = col + " IS NOT NULL"
		}
		*q = q.Where(predicate)
	}
	return q.err
}

// freezeKeys validates every assigned component even when no readback was
// requested. Some engines permit NULLs in a composite primary key.
func freezeKeys[T any](q Query[T], args []any) error {
	var generated string
	if q.model.ID != nil {
		generated = q.model.generatedColumn()
		if generated == "" {
			return errors.New("expected one generated key component")
		}
	}
	cols := q.model.insertColumns()
	for _, key := range q.model.keys() {
		if key == generated {
			continue
		}
		i := slices.Index(cols, key)
		if i < 0 {
			return errors.New("missing inserted key")
		}
		v, err := driver.DefaultParameterConverter.ConvertValue(args[i])
		if err != nil || nullValue(v) {
			return errors.New("invalid inserted key")
		}
		args[i] = v
	}
	return nil
}

// validateValues compares the actual bound arguments after before-create hooks.
func validateValues[T any](q Query[T], values []any) error {
	return q.validateValues(values)
}

// validateValues converts the operands for this operation without copying its query.
func (q *Query[T]) validateValues(values []any) error {
	for i, value := range values {
		if nilWriteValue(value) {
			values[i] = nil
		}
	}
	if !q.appendOnly && len(q.model.Keys) > 1 {
		if err := freezeKeys(*q, values); err != nil {
			return err
		}
	} else if !q.appendOnly && q.model.ID == nil {
		i := slices.Index(q.model.insertColumns(), q.model.keys()[0])
		if i < 0 {
			return errors.New("missing assigned key")
		}
		key, err := driver.DefaultParameterConverter.ConvertValue(values[i])
		if err != nil || nullValue(key) || key == "" {
			return errors.New("invalid assigned key")
		}
		values[i] = key
	}
	for _, rule := range q.rules {
		i := slices.Index(q.model.insertColumns(), rule.Column)
		if i < 0 {
			return ErrScope
		}
		a, err := driver.DefaultParameterConverter.ConvertValue(values[i])
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(a, rule.Value) {
			return ErrScope
		}
		// Execute the checked value even when the input is a stateful driver.Valuer.
		values[i] = rule.Value
	}
	if q.model.Deleted != "" {
		i := slices.Index(q.model.insertColumns(), q.model.Deleted)
		if i >= 0 {
			v, err := driver.DefaultParameterConverter.ConvertValue(values[i])
			values[i] = v
			if err != nil || v != nil {
				return ErrScope
			}
		}
	}
	return nil
}

// protectedColumn prevents assignment to a visibility column, even on a filtered update.
func protectedColumn[T any](q Query[T], col string) bool {
	for _, r := range q.rules {
		if col == r.Column {
			return true
		}
	}
	return false
}

// Restore affects only deleted records inside the active application scope.
func (q Query[T]) Restore(ctx context.Context) (int64, error) {
	if q.model.Deleted == "" {
		return 0, errors.New("model does not support soft deletion")
	}
	q.deletedOnly = false
	return modifyRows(ctx, &q, "restore", []string{q.model.Deleted}, []any{nil})
}

// authorizePage verifies supplied identities before attaching children under a mandatory scope.
// Compound keys cannot be relation endpoints in this generator.
func authorizePage[T any](ctx context.Context, q Query[T], d DB, rows []T) error {
	if len(q.loads) == 0 || d.cfg.Policy == nil && q.model.Deleted == "" {
		return nil
	}
	if len(q.model.keys()) != 1 {
		return ErrScope
	}
	col := q.model.keys()[0]
	keyIndex := slices.Index(q.model.Columns, col)
	if keyIndex < 0 {
		return ErrScope
	}
	dest := make([]any, len(q.model.Columns))
	for group := range slices.Chunk(rows, 500) {
		ids := make([]any, 0, len(group))
		seen := make(map[any]bool, len(group))
		for i := range group {
			q.model.Bind(&group[i], dest)
			key, err := boundFieldValue(dest[keyIndex])
			if err != nil || nullValue(key) || !reflect.TypeOf(key).Comparable() {
				return ErrScope
			}
			if !seen[key] {
				seen[key] = true
				ids = append(ids, key)
			}
		}
		root := q.model.Query(d)
		root.deletedOnly = q.deletedOnly
		n, err := root.Where(col+" IN ?", ids...).Count(ctx)
		if err != nil {
			return err
		}
		if n != int64(len(ids)) {
			return ErrScope
		}
	}
	return nil
}
