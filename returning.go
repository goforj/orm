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
	return q.omitDefaults(defaults).createReturning(ctx, row, nil)
}

// createReturning withholds generated values until hooks and transaction cleanup succeed.
func (q Query[T]) createReturning(ctx context.Context, row T, required []Constraint) (T, error) {
	rows := []T{row}
	if err := q.insertRows(ctx, rows, true, required); err != nil {
		var zero T
		return zero, err
	}
	return rows[0], nil
}

// freezeKeys evaluates each component once before a compound identity is used twice.
func (q Query[T]) freezeKeys(args []any) error {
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
func (q Query[T]) reloadInserted(ctx context.Context, table string, row *T, args []any, e *Event) error {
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
	var stored T
	lookup, err := q.storedRow(ctx, table, &stored)
	if err != nil {
		return err
	}
	if err := lookup(); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrScope
		}
		return err
	}
	if hook, ok := any(&stored).(AfterFinder); ok {
		if err := hook.AfterFind(ctx, q.db.callback(*e)); err != nil {
			return err
		}
	}
	*row = stored
	return nil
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
	if err := owner.writable(true); err != nil {
		return zero, err
	}
	if err := path.loadError(); err != nil {
		return zero, err
	}
	if path.child.appendOnly {
		return zero, errors.New("cannot reload an inserted keyless child")
	}
	if path.local != "" || path.through != nil || path.limit >= 0 || path.child.order != "" || len(path.child.loads) > 0 || len(owner.model.keys()) != 1 {
		return zero, errors.New("expected a direct child relationship")
	}
	required := []Constraint{{Column: path.remote, Value: id}}
	for _, f := range path.child.filters {
		if f.op != "= ?" || len(f.args) != 1 {
			return zero, errors.New("related create requires equality conditions")
		}
		required = append(required, Constraint{Column: f.column, Value: f.args[0]})
	}
	if err := path.child.model.assignRequired(&child, required); err != nil {
		return zero, err
	}
	var saved C
	err := owner.db.run(ctx, owner.model.Name, "create_related", true, true, func(ctx context.Context, tx DB, e *Event) error {
		owner, err := owner.secure(ctx, tx, true)
		if err != nil {
			return err
		}
		if tx.cfg.Dialect != SQLite {
			owner = owner.ForUpdate()
		}
		if _, err := Value[K](ctx, owner, owner.model.keys()[0]); err != nil {
			return err
		}
		saved, err = path.child.model.Query(tx).createReturning(ctx, child, required)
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
		value := reflect.ValueOf(r.Value)
		if field.Kind() == reflect.Pointer && value.IsValid() && value.Type() == field.Type().Elem() {
			ptr := reflect.New(value.Type())
			ptr.Elem().Set(value)
			value = ptr
		}
		if !value.IsValid() || !value.Type().AssignableTo(field.Type()) || !field.IsZero() && !reflect.DeepEqual(field.Interface(), value.Interface()) {
			return ErrScope
		}
		bound, err := driver.DefaultParameterConverter.ConvertValue(value.Interface())
		if err != nil || nullValue(bound) {
			return ErrScope
		}
		required[i].Value = bound
		field.Set(value)
	}
	return nil
}
