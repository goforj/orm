package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
)

// InsertReturning returns the stored row with database defaults and trigger changes.
// Name only the defaulted columns that the database should supply.
func (q Query[T]) InsertReturning(ctx context.Context, row T, defaults ...string) (T, error) {
	return createReturning(ctx, omitDefaults(q, defaults), row, nil)
}

// createReturning withholds generated values until hooks and transaction cleanup succeed.
func createReturning[T any](ctx context.Context, q Query[T], row T, required []Constraint) (T, error) {
	rows := []T{row}
	if err := insertRows(ctx, q, rows, true, required); err != nil {
		var zero T
		return zero, err
	}
	return rows[0], nil
}

// freezeKeys evaluates each component once before a compound identity is used twice.
func freezeKeys[T any](q Query[T], args []any) error {
	for _, key := range q.model.keys() {
		i := slices.Index(q.model.insertColumns(), key)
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

// reloadInserted uses the actual bound key instead of re-evaluating application valuers.
func reloadInserted[T any](ctx context.Context, q Query[T], table string, row *T, args []any, e *Event) error {
	for _, key := range q.model.keys() {
		var value any
		if q.model.ID != nil {
			value = *q.model.ID(row)
		} else {
			i := slices.Index(q.model.insertColumns(), key)
			if i < 0 {
				return errors.New("missing inserted key")
			}
			value = args[i]
		}
		q = q.Where(key+" = ?", value)
	}
	return reloadStored(ctx, q, table, row, e)
}

// reloadStored checks read visibility before exposing database defaults or running AfterFind.
func reloadStored[T any](ctx context.Context, q Query[T], table string, row *T, e *Event) error {
	var stored T
	lookup, err := storedRow(ctx, q, table, &stored)
	if err != nil {
		return err
	}
	if err := lookup(); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrScope
		}
		return err
	}
	if err := afterReadback(ctx, q, &stored, e); err != nil {
		return err
	}
	*row = stored
	return nil
}

// afterReadback allows presentation changes but rolls back a write if the
// returned key would redirect the caller's next Save or DeleteRecord.
func afterReadback[T any](ctx context.Context, q Query[T], row *T, e *Event) error {
	hook, ok := any(row).(AfterFinder)
	if !ok {
		return nil
	}
	keys, err := q.model.identity(row)
	if err != nil {
		return err
	}
	if err := hook.AfterFind(ctx, q.db.callback(*e)); err != nil {
		return err
	}
	return q.model.checkIdentity(row, keys)
}

type ownerSource[P any, K comparable] interface{ byKey(K) Query[P] }

// InsertRelated creates a direct child of one visible owner. The path's simple equality
// conditions supply required fields, including a polymorphic discriminator.
func InsertRelated[P, C any, K comparable](ctx context.Context, source ownerSource[P, K], id K, path Path[P, C], child C) (C, error) {
	var zero C
	if missingInput(source) {
		return zero, errors.New("missing owner query")
	}
	owner := source.byKey(id)
	if err := checkWrite(owner, true); err != nil {
		return zero, err
	}
	if err := path.loadError(); err != nil {
		return zero, err
	}
	if path.child.appendOnly {
		return zero, errors.New("cannot reload an inserted keyless child")
	}
	if path.local != "" || path.through != nil || path.limit >= 0 || path.child.order != "" || len(path.children) > 0 || len(owner.model.keys()) != 1 {
		return zero, errors.New("expected a direct child relationship")
	}
	required := []Constraint{{Column: path.remote, Value: id}}
	for _, f := range predicates(path.child) {
		if f.op != "= ?" || len(f.args) != 1 {
			return zero, errors.New("related create requires equality conditions")
		}
		required = append(required, Constraint{Column: f.column, Value: f.args[0]})
	}
	if err := path.child.model.assignRequired(&child, required); err != nil {
		return zero, err
	}
	// byKey added one private scalar predicate. Use the same frozen argument
	// as the foreign key even when Value depends on mutable application state.
	owner.filters[len(owner.filters)-1].args[0] = required[0].Value
	var saved C
	err := owner.db.run(ctx, owner.model.Name, "create_related", true, true, func(ctx context.Context, tx DB, e *Event) error {
		owner, err := secureQuery(ctx, owner, tx, true)
		if err != nil {
			return err
		}
		if tx.cfg.Dialect != SQLite {
			owner = owner.ForUpdate()
		}
		if _, err := Value[K](ctx, owner, owner.model.keys()[0]); err != nil {
			return err
		}
		saved, err = createReturning(ctx, path.child.model.Query(tx), child, required)
		if err == nil {
			e.Rows = 1
		}
		return err
	})
	if err != nil {
		return zero, err
	}
	return saved, nil
}

// assignRequired uses generated scan destinations so nullable foreign keys get a fresh
// pointer and conflicting caller values are rejected before a transaction starts.
func (m *Model[T]) assignRequired(row *T, required []Constraint) error {
	dest := make([]any, len(m.Columns))
	m.Bind(row, dest)
	for i, r := range required {
		index := slices.Index(m.Columns, r.Column)
		if index < 0 || !m.writable(r.Column) {
			return errors.New("invalid relationship column")
		}
		slot := reflect.ValueOf(dest[index])
		if slot.Kind() != reflect.Pointer || slot.IsNil() {
			return errors.New("invalid relationship binding")
		}
		field := slot.Elem()
		// A failed hook must not mutate a reusable path's predicate.
		input := typedArgument(r.Value)
		bound, err := relationshipKey(input)
		if err != nil {
			return ErrScope
		}
		// typedArgument leaves opaque pointers intact. Rehydrate those codecs
		// through Scan so the hook owns the destination without copying internal state.
		if _, ok := input.(fieldCodec); ok && reflect.TypeOf(input).Kind() == reflect.Pointer && input == r.Value {
			input = bound
		}
		value, err := requiredValue(field.Type(), reflect.ValueOf(input), bound)
		if err != nil || !field.IsZero() && !reflect.DeepEqual(field.Interface(), value.Interface()) {
			return ErrScope
		}
		required[i].Value = bound
		field.Set(value)
	}
	return nil
}

// requiredValue converts a parent identity only when the child can store it losslessly.
// The original driver value remains the constraint checked after BeforeCreate.
func requiredValue(target reflect.Type, value reflect.Value, bound driver.Value) (reflect.Value, error) {
	if value.Type().AssignableTo(target) {
		return value, nil
	}
	if target.Kind() == reflect.Pointer {
		if value.Kind() == reflect.Pointer || target.Elem().Kind() == reflect.Pointer {
			return reflect.Value{}, ErrScope
		}
		item, err := requiredValue(target.Elem(), value, bound)
		if err != nil {
			return reflect.Value{}, err
		}
		ptr := reflect.New(target.Elem())
		ptr.Elem().Set(item)
		return ptr, nil
	}
	dst := reflect.New(target)
	if scanner, ok := dst.Interface().(sql.Scanner); ok {
		if err := scanner.Scan(bound); err != nil {
			return reflect.Value{}, ErrScope
		}
		actual, err := relationshipKey(dst.Elem().Interface())
		if err != nil || !reflect.DeepEqual(actual, bound) {
			return reflect.Value{}, ErrScope
		}
		return dst.Elem(), nil
	}
	if text, ok := bound.(string); ok && target.Kind() == reflect.String {
		dst.Elem().SetString(text)
		return dst.Elem(), nil
	}
	if n, ok := bound.(int64); ok && target.Kind() >= reflect.Int && target.Kind() <= reflect.Int64 && !target.OverflowInt(n) {
		dst.Elem().SetInt(n)
		return dst.Elem(), nil
	}
	return reflect.Value{}, ErrScope
}

// DefaultInsert limits omitted fields to a single insert operation.
type DefaultInsert[T any] struct{ source Query[T] }

// Defaults asks the database to supply selected fields declared with defaults.
func (q Query[T]) Defaults(first column[T], more ...column[T]) DefaultInsert[T] {
	return DefaultInsert[T]{omitDefaults(q, columnNames(q, first, more))}
}

// InsertReturning reads the stored row after database defaults and triggers run.
func (i DefaultInsert[T]) InsertReturning(ctx context.Context, row T) (T, error) {
	return i.source.InsertReturning(ctx, row)
}

// Insert writes back the generated identity only after the insert succeeds.
func (i DefaultInsert[T]) Insert(ctx context.Context, row *T) error {
	return i.source.Insert(ctx, row)
}
