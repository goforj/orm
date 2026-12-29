package orm

import (
	"slices"
	"strings"
	"sync/atomic"
)

// tablePlans limits the number of handwritten mappings retained by a session.
// Slots keep only names and SQL templates, never model pointers or bound values.
type tablePlans [8]atomic.Pointer[tablePlan]

// tablePlan uses the logical name only to choose a slot. Each SQL template also
// checks the resolved physical table, dialect and complete statement shape.
type tablePlan struct {
	name  string
	plans modelSQL
}

// forTable returns an existing entry or admits a bounded name on first use.
// Excess mappings use the ordinary compiler without evicting a hot entry.
func (p *tablePlans) forTable(name string) *modelSQL {
	if name == "" || len(name) > 256 {
		return nil
	}
	for i := range p {
		entry := p[i].Load()
		if entry == nil {
			next := &tablePlan{name: strings.Clone(name), plans: modelSQL{shared: true}}
			if p[i].CompareAndSwap(nil, next) {
				return &next.plans
			}
			entry = p[i].Load()
		}
		if entry.name == name {
			return &entry.plans
		}
	}
	return nil
}

// modelSQL remembers the first successful shape per operation. Handwritten
// mappings share a set per Open, so hook metadata must come from the current
// type. Generated mappings have a separate set for each constructor.
type modelSQL struct {
	lookup, count, insert, update, remove atomic.Pointer[sqlShape]
	positive, negative                    atomic.Pointer[booleanPlan]
	read, filteredCount                   atomic.Pointer[filterPlan]
	filteredUpdate, filteredDelete        atomic.Pointer[filterPlan]
	createHooks, shared                   bool
}

// booleanPlan keeps a fixed comparison and its count SQL separate from bound equality.
type booleanPlan struct {
	term  [1]predicate
	count atomic.Pointer[sqlShape]
}

// booleanSlot separates statements with different literals even for the same column.
func (m *modelSQL) booleanSlot(op string) *atomic.Pointer[booleanPlan] {
	switch op {
	case equalTrue:
		return &m.positive
	case equalFalse:
		return &m.negative
	default:
		return nil
	}
}

// booleanFilter shares only one immutable, argument-free term per truth value.
func (m *modelSQL) booleanFilter(column, op string) []predicate {
	slot := m.booleanSlot(op)
	if slot == nil {
		return nil
	}
	plan := slot.Load()
	if plan == nil {
		if len(column) > 4096 {
			return nil
		}
		candidate := &booleanPlan{term: [1]predicate{{column: strings.Clone(column), op: op}}}
		slot.CompareAndSwap(nil, candidate)
		plan = slot.Load()
	}
	if plan.term[0].column != column {
		return nil
	}
	return plan.term[:]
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
	return q.single.present() || len(q.filters) == 1 && q.filters[0].compile == nil && q.filters[0].op == "= ?" && len(q.filters[0].args) == 1
}

// readSlots keeps point queries and fixed booleans on their compact plans.
// More general counts need their own slot because the same filters also select rows.
func (q *Query[T]) readSlots(dialect Dialect, projection string, aggregate bool, cols []string, calculations []Calculation[T], partition rowPartition) (*atomic.Pointer[sqlShape], *atomic.Pointer[filterPlan]) {
	if q.plans == nil || q.err != nil || q.db.cfg.Dialect != dialect || partition.column != "" || q.lock || len(calculations) > 0 {
		return nil, nil
	}
	simple := !q.distinct && q.order == "" && q.offset == 0
	if aggregate {
		if !simple || projection != "COUNT(*)" || len(cols) != 0 {
			return nil, nil
		}
		if q.equality() {
			return &q.plans.count, nil
		}
		if len(q.filters) == 0 {
			return nil, nil
		}
		if q.prefix == nil && len(q.filters) == 1 {
			if slot := q.plans.booleanCount(&q.filters[0]); slot != nil {
				return slot, nil
			}
		}
		return nil, &q.plans.filteredCount
	}
	if projection != "" || q.prefix != nil {
		return nil, nil
	}
	if simple && q.limit == 1 && q.equality() {
		return &q.plans.lookup, nil
	}
	if q.order != "" || len(q.filters) != 0 {
		return nil, &q.plans.read
	}
	return nil, nil
}

// booleanCount accepts only the original immutable term, never a derived filter.
func (m *modelSQL) booleanCount(term *predicate) *atomic.Pointer[sqlShape] {
	if slot := m.booleanSlot(term.op); slot != nil {
		if plan := slot.Load(); plan != nil && &plan.term[0] == term {
			return &plan.count
		}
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

// filteredChangeSlot admits only hard deletes and plain assignments with private
// bindings. Keep the compiled SQL separate from both reads and point writes.
func filteredChangeSlot[T any](q *Query[T], op string, cols []string, values []any, binding changeBinding) *atomic.Pointer[filterPlan] {
	if q.plans == nil || q.prefix != nil || !q.filtered() {
		return nil
	}
	if op == "delete" && len(cols) == 0 {
		return &q.plans.filteredDelete
	}
	if op != "update" || binding != ownedBindings || len(q.model.Storage) != 0 || len(cols) == 0 {
		return nil
	}
	for i, col := range cols {
		field, ok := typedAssignment[T](values[i])
		if !ok || field.model != q.model || field.name != col {
			return nil
		}
		if _, add := field.value.(increment); add {
			return nil
		}
	}
	return &q.plans.filteredUpdate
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
