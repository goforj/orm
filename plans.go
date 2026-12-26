package orm

import (
	"slices"
	"strings"
	"sync/atomic"
)

// modelSQL belongs to one generated constructor. Each slot remembers only the
// first successful shape, so dynamic tables and projections cannot grow a map.
type modelSQL struct {
	list                                  atomic.Pointer[listSQL]
	lookup, count, insert, update, remove atomic.Pointer[sqlShape]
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
	shape := newSQLShape(d, table, column, field, cols, text)
	slot.CompareAndSwap(nil, &shape)
}

// newSQLShape owns its identifiers even if the caller later replaces the mapping.
func newSQLShape(d DB, table, column, field string, cols []string, text string) sqlShape {
	names := make([]string, len(cols))
	for i, col := range cols {
		names[i] = strings.Clone(col)
	}
	return sqlShape{
		dialect: Dialect(strings.Clone(string(d.cfg.Dialect))),
		table:   strings.Clone(table), column: strings.Clone(column), field: strings.Clone(field),
		columns: names, text: text,
	}
}

// equality selects one ordinary comparison after policies and visibility filters have run.
func (q *Query[T]) equality() bool {
	return q.plans != nil && q.prefix == nil && len(q.filters) == 1 && q.filters[0].compile == nil && q.filters[0].op == "= ?" && len(q.filters[0].args) == 1
}

// readSlot admits lookups and counts whose only variable SQL parts are the
// resolved table, projection, dialect and one comparison column.
func (q *Query[T]) readSlot(dialect Dialect, projection string, aggregate bool, cols []string, calculations []Calculation[T]) *atomic.Pointer[sqlShape] {
	if !q.equality() || q.db.cfg.Dialect != dialect || q.distinct || q.partition != "" || q.order != "" || q.lock || q.offset != 0 || len(calculations) > 0 {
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

// singleInsert uses the actual insert column list, including omitted defaults.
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
	text, err := d.insertSQL(name, cols, q.model.ID != nil, 1, suffix)
	if err == nil && q.plans != nil && len(cols) > 0 {
		remember(&q.plans.insert, d, name, key, "", cols, text)
	}
	return text, err
}

// listSQL retains one ordered filter shape without holding caller arguments.
type listSQL struct {
	sqlShape
	order         string
	limit, offset int
	terms         []listTerm
}

// listTerm excludes closures and variadic operands from reusable list SQL.
type listTerm struct{ column, op string }

// listCandidate excludes projections and clauses with their own compilation rules.
func (q *Query[T]) listCandidate(d DB, projection string, aggregate bool, calculations []Calculation[T]) bool {
	return q.plans != nil && !aggregate && projection == "" && len(calculations) == 0 &&
		q.prefix == nil && !q.distinct && q.partition == "" && !q.lock &&
		q.db.cfg.Dialect == d.cfg.Dialect && len(q.filters) > 0
}

// listArgs binds only the current invocation, preserving the compiler's argument order.
func listArgs(filters []predicate) []any {
	if len(filters) == 1 {
		return slices.Clip(filters[0].args)
	}
	args := make([]any, len(filters))
	for i, f := range filters {
		args[i] = f.args[0]
	}
	return args
}

// matchesList checks each SQL input after policy and routing decisions.
func (s *listSQL) matchesList(d DB, table string, cols []string, filters []predicate, order string, limit, offset int) bool {
	if s.limit != limit || s.offset != offset || s.order != order || len(s.terms) != len(filters) || !s.matches(d, table, "", "", cols) {
		return false
	}
	for i, f := range filters {
		if f.compile != nil || len(f.args) != 1 || f.column != s.terms[i].column || f.op != s.terms[i].op {
			return false
		}
	}
	return true
}

// rememberList admits only simple scalar comparisons whose SQL never depends on their values.
func (q *Query[T]) rememberList(d DB, table string, cols []string, text string) {
	if len(text) > 4096 {
		return
	}
	for _, f := range q.filters {
		if f.compile != nil || len(f.args) != 1 {
			return
		}
		switch f.op {
		case "= ?", "<> ?", "< ?", "> ?", "<= ?", ">= ?":
		default:
			return
		}
	}
	s := &listSQL{
		sqlShape: newSQLShape(d, table, "", "", cols, text),
		order:    strings.Clone(q.order), limit: q.limit, offset: q.offset,
		terms: make([]listTerm, len(q.filters)),
	}
	for i, f := range q.filters {
		s.terms[i] = listTerm{strings.Clone(f.column), strings.Clone(f.op)}
	}
	q.plans.list.CompareAndSwap(nil, s)
}
