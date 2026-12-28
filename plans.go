package orm

import (
	"slices"
	"strings"
	"sync/atomic"
)

// modelSQL belongs to one generated constructor. Each slot remembers only the
// first successful shape, so dynamic tables and projections cannot grow a map.
type modelSQL struct {
	lookup, count, insert, update, remove atomic.Pointer[sqlShape]
	createHooks                           bool
}

// sqlShape holds SQL text and identifiers only. Argument values, sessions and
// server resources never outlive the call through this structure.
type sqlShape struct {
	dialect              Dialect
	table, column, field string
	columns              []string
	text                 string
}

// matches compares the full mapping since callers can replace a model's columns.
func (s *sqlShape) matches(d DB, table, column, field string, cols []string) bool {
	return s != nil && s.dialect == d.cfg.Dialect && s.table == table && s.column == column && s.field == field && slices.Equal(s.columns, cols)
}

// remember detaches identifiers from caller storage before publishing immutable SQL.
func remember(slot *atomic.Pointer[sqlShape], d DB, table, column, field string, cols []string, text string) {
	if len(text) > 4096 || slot.Load() != nil {
		return
	}
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = strings.Clone(col)
	}
	slot.CompareAndSwap(nil, &sqlShape{
		dialect: Dialect(strings.Clone(string(d.cfg.Dialect))),
		table:   strings.Clone(table), column: strings.Clone(column), field: strings.Clone(field),
		columns: names, text: text,
	})
}

// equality selects one ordinary comparison after policies and visibility filters have run.
func (q *Query[T]) equality() bool {
	if q.plans == nil || q.prefix != nil {
		return false
	}
	return q.single.args != nil || len(q.filters) == 1 && q.filters[0].compile == nil && q.filters[0].op == "= ?" && len(q.filters[0].args) == 1
}

// readSlot admits lookups and counts whose only variable SQL parts are the
// resolved table, projection, dialect and one comparison column.
func (q *Query[T]) readSlot(dialect Dialect, projection string, aggregate bool, cols []string, calculations []Calculation[T], partition rowPartition) *atomic.Pointer[sqlShape] {
	if !q.equality() || q.db.cfg.Dialect != dialect || q.distinct || partition.column != "" || q.order != "" || q.lock || q.offset != 0 || len(calculations) > 0 {
		return nil
	}
	if aggregate && projection == "COUNT(*)" && len(cols) == 0 {
		return &q.plans.count
	}
	if !aggregate && projection == "" && q.limit == 1 {
		return &q.plans.lookup
	}
	return nil
}

// changeSlot excludes expressions and storage codecs, which need their own binding logic.
func (q *Query[T]) changeSlot(op string, cols []string, values []any) (*atomic.Pointer[sqlShape], Assignment[T]) {
	var zero Assignment[T]
	if !q.equality() {
		return nil, zero
	}
	if op == "delete" && len(cols) == 0 {
		return &q.plans.remove, zero
	}
	if op != "update" || len(cols) != 1 || len(q.model.Storage) != 0 {
		return nil, zero
	}
	field, ok := values[0].(Assignment[T])
	if !ok || field.model != q.model || field.name != cols[0] {
		return nil, zero
	}
	if _, add := field.value.(increment); add {
		return nil, zero
	}
	return &q.plans.update, field
}

// singleInsert matches the validated physical table and current insert columns
// before quoting them. A cached statement already contains the dialect's quotes.
func (q *Query[T]) singleInsert(name string, returning bool) (string, error) {
	d := q.db
	key := ""
	if returning {
		key = q.model.generatedColumn()
	}
	cols := q.model.insertColumns()
	if q.plans != nil && len(cols) > 0 && (!returning || key != "") {
		if plan := q.plans.insert.Load(); plan.matches(d, name, key, "", cols) {
			return plan.text, nil
		}
	}
	suffix := ""
	if returning {
		quoted, err := d.quote(key)
		if err != nil {
			return "", err
		}
		suffix = " RETURNING " + quoted
	}
	text, err := d.insertSQL(d.quotedName(name), cols, q.model.ID != nil, 1, suffix)
	if err == nil && q.plans != nil && len(cols) > 0 {
		remember(&q.plans.insert, d, name, key, "", cols, text)
	}
	return text, err
}
