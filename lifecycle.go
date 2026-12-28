package orm

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"time"
)

// BeforeSaver validates a complete record before create or save.
type BeforeSaver interface {
	BeforeSave(context.Context, DB) error
}

// AfterSaver can veto a complete write before commit.
type AfterSaver interface {
	AfterSave(context.Context, DB) error
}

// BeforeUpdater normalizes a complete record during Save.
type BeforeUpdater interface {
	BeforeUpdate(context.Context, DB) error
}

// AfterUpdater sees a saved record in its transaction.
type AfterUpdater interface {
	AfterUpdate(context.Context, DB) error
}

// BeforeDeleter validates an explicit record deletion.
type BeforeDeleter interface {
	BeforeDelete(context.Context, DB) error
}

// AfterDeleter can veto an explicit record deletion.
type AfterDeleter interface {
	AfterDelete(context.Context, DB) error
}

// AfterFinder runs after a model page has closed its cursor and attached children.
type AfterFinder interface {
	AfterFind(context.Context, DB) error
}

// ErrRecursion rejects a hook that re-enters its own operation through the supplied session.
var ErrRecursion = errors.New("orm: recursive hook")

type frame struct {
	table, op string
	parent    *frame
}

// callback limits cycle detection to calls that originate in a hook.
func (d DB) callback(e Event) DB {
	d.frame = &frame{e.Table, e.Operation, d.frame}
	return d
}

// Chain runs before callbacks in registration order and unwinds after callbacks on success.
func Chain(list ...Hooks) Hooks {
	list = append([]Hooks(nil), list...)
	var out Hooks
	for _, item := range list {
		if item.Before != nil {
			out.Before = func(ctx context.Context, db DB, e Event) error {
				for _, h := range list {
					if h.Before != nil {
						if err := h.Before(ctx, db, e); err != nil {
							return err
						}
					}
				}
				return nil
			}
		}
		if item.After != nil {
			out.After = func(ctx context.Context, db DB, e Event) error {
				for i := len(list) - 1; i >= 0; i-- {
					if f := list[i].After; f != nil {
						if err := f(ctx, db, e); err != nil {
							return err
						}
					}
				}
				return nil
			}
		}
		if item.Observe != nil {
			out.Observe = func(e Event, t time.Duration, err error) {
				for _, h := range list {
					if h.Observe != nil {
						h.Observe(e, t, err)
					}
				}
			}
		}
	}
	return out
}

// hasCreateHooks reuses the method set check for generated queries. Handwritten
// queries can also be used without a prepared constructor.
func (q *Query[T]) hasCreateHooks() bool {
	if q.plans != nil && !q.plans.shared {
		return q.plans.createHooks
	}
	return supportsCreateHooks[T]()
}

// supportsCreateHooks only inspects the method set of *T. A typed nil avoids
// constructing or retaining a record when the query is prepared.
func supportsCreateHooks[T any]() bool {
	row := any((*T)(nil))
	_, a := row.(BeforeCreator)
	_, b := row.(AfterCreator)
	_, c := row.(BeforeSaver)
	_, d := row.(AfterSaver)
	return a || b || c || d
}

// recordHooks limits field copies to callbacks that can edit the pending record.
func recordHooks(row any, op string) bool {
	if op == "delete" {
		_, before := row.(BeforeDeleter)
		_, after := row.(AfterDeleter)
		return before || after
	}
	_, a := row.(BeforeSaver)
	_, b := row.(AfterSaver)
	_, c := row.(BeforeUpdater)
	_, d := row.(AfterUpdater)
	return a || b || c || d
}

// isolateHookFields gives pending writes their own mapped buffers and scalar
// pointers. A rejected hook must not change the key or input of a later retry.
func isolateHookFields[T any](m *Model[T], row *T, dest []any) {
	if m.Bind == nil {
		// Write-only mappings do not expose addressable scan destinations.
		return
	}
	m.Bind(row, dest)
	for i, slot := range dest {
		v := reflect.ValueOf(slot)
		if v.Kind() != reflect.Pointer || v.IsNil() {
			continue
		}
		field := v.Elem()
		if len(m.Storage) != 0 && m.Storage[m.Columns[i]].serialized() {
			field.Set(cloneSerializedValue(field, make(map[serializedReference]reflect.Value)))
			continue
		}
		kind := field.Kind()
		if kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Struct && sqlNullable(field.Type()) {
			field.Set(reflect.ValueOf(typedArgument(field.Interface())))
		}
	}
}

// beforeWrite permits normalization before binding the row.
func beforeWrite(ctx context.Context, d DB, row any, op string) error {
	if op == "delete" {
		if h, ok := row.(BeforeDeleter); ok {
			return h.BeforeDelete(ctx, d)
		}
		return nil
	}
	if h, ok := row.(BeforeSaver); ok {
		if err := h.BeforeSave(ctx, d); err != nil {
			return err
		}
	}
	if op == "create" {
		if h, ok := row.(BeforeCreator); ok {
			return h.BeforeCreate(ctx, d)
		}
	} else if h, ok := row.(BeforeUpdater); ok {
		return h.BeforeUpdate(ctx, d)
	}
	return nil
}

// afterWrite runs while database side effects can still be rolled back.
func afterWrite(ctx context.Context, d DB, row any, op string) error {
	if op == "delete" {
		if h, ok := row.(AfterDeleter); ok {
			return h.AfterDelete(ctx, d)
		}
		return nil
	}
	if op == "create" {
		if h, ok := row.(AfterCreator); ok {
			if err := h.AfterCreate(ctx, d); err != nil {
				return err
			}
		}
	} else if h, ok := row.(AfterUpdater); ok {
		if err := h.AfterUpdate(ctx, d); err != nil {
			return err
		}
	}
	if h, ok := row.(AfterSaver); ok {
		return h.AfterSave(ctx, d)
	}
	return nil
}

// Save inserts a record with an unset generated key or replaces an existing row, including zero values.
func (q Query[T]) Save(ctx context.Context, row *T) error {
	if row != nil && q.model.ID != nil && *q.model.ID(row) == 0 {
		return q.Insert(ctx, row)
	}
	return writeRecord(ctx, q, row, "update")
}

// DeleteRecord invokes record callbacks for an existing identity within the current scope.
func (q Query[T]) DeleteRecord(ctx context.Context, row *T) error {
	return writeRecord(ctx, q, row, "delete")
}

// writeRecord locks and validates the original key before callbacks can produce side effects.
func writeRecord[T any](ctx context.Context, q Query[T], row *T, op string) error {
	if row == nil {
		return errors.New("missing record")
	}
	if err := checkWrite(q, q.filtered()); err != nil {
		return err
	}
	pending := *row
	keys, err := q.model.identity(row)
	if err != nil {
		return err
	}
	for i, col := range q.model.keys() {
		q = q.Where(col+" = ?", keys[i])
	}
	err = q.db.run(ctx, q.model.Name, op, true, true, func(ctx context.Context, d DB, e *Event) error {
		scoped, err := secureQuery(ctx, q, d, true)
		if err != nil {
			return err
		}
		name, err := d.tableName(scoped.model.Name)
		if err != nil {
			return err
		}
		if err := lockRow(ctx, scoped, d.quotedName(name)); err != nil {
			return err
		}
		if recordHooks(&pending, op) {
			isolateHookFields(q.model, &pending, make([]any, len(q.model.Columns)))
		}
		hook := d.callback(*e)
		if err := beforeWrite(ctx, hook, &pending, op); err != nil {
			return err
		}
		if err := q.model.checkIdentity(&pending, keys); err != nil {
			return err
		}
		fields := q.model.insertColumns()
		args := make([]any, len(fields))
		q.model.logicalValues(&pending, args)
		if err := validateValues(scoped, args); err != nil {
			return err
		}
		var cols []string
		var values []any
		if op == "update" {
			for i, col := range fields {
				if q.model.writable(col) && !protectedColumn(scoped, col) {
					cols = append(cols, col)
					values = append(values, args[i])
				}
			}
			if len(cols) == 0 {
				return errors.New("no mutable fields")
			}
		} else if col := q.model.Deleted; col != "" {
			cols = []string{col}
			values = []any{time.Now().UTC()}
		}
		if err := changeTable(ctx, scoped, e, name, op, cols, values, borrowedBindings); err != nil {
			return err
		}
		if e.Rows != 1 && !(d.cfg.Dialect == MySQL && op == "update" && e.Rows == 0) {
			return sql.ErrNoRows
		}
		if err := afterWrite(ctx, hook, &pending, op); err != nil {
			return err
		}
		return q.model.checkIdentity(&pending, keys)
	})
	if err == nil {
		*row = pending
	}
	return err
}

// identity copies key values in declared order, independent of column order.
func (m *Model[T]) identity(row *T) ([]any, error) {
	dest := make([]any, len(m.Columns))
	m.Bind(row, dest)
	keys := make([]any, len(m.keys()))
	for i, k := range m.keys() {
		idx := slices.Index(m.Columns, k)
		if idx < 0 {
			return nil, errors.New("unmapped key")
		}
		v, err := boundFieldValue(dest[idx])
		if err != nil || nullValue(v) {
			return nil, errors.New("invalid key")
		}
		keys[i] = v
	}
	return cloneArgs(keys), nil
}

// checkIdentity prevents a callback from redirecting or misreporting a write.
func (m *Model[T]) checkIdentity(row *T, want []any) error {
	got, err := m.identity(row)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(got, want) {
		return errors.New("hook changed record identity")
	}
	return nil
}

// lockRow checks visibility on the exact physical table selected for the write.
func lockRow[T any](ctx context.Context, q Query[T], table string) error {
	text, args, err := lockedLookup(ctx, q, table, "1")
	if err != nil {
		return err
	}
	var found int
	return q.db.scanRow(ctx, text, args, &found)
}
