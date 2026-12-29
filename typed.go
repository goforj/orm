package orm

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Condition belongs to one model, even when two tables share a column name.
type Condition[T any] struct {
	model           *Model[T]
	left, op, right string
	args            []any
	source          conditionSource
}

// Eq compares this expression with a bound value of the field's Go type.
func (c Column[T, V]) Eq(value V) Condition[T] { return c.compare("= ?", value) }

// boolOnly has one possible type argument (*bool) when V is exactly bool.
// Go can infer it on existing selectors without admitting named types with custom encodings.
type boolOnly[V any] interface {
	*V
	*bool
}

// Is compares a Boolean column with a SQL constant. NULL never matches.
// The value appears in SQL logs. Use Eq to bind it for driver conversion.
func (c Column[T, V]) Is[Boolean boolOnly[V]](value bool) Condition[T] {
	return Condition[T]{model: c.model, left: c.name, op: booleanOperator(value)}
}

// IsTrue selects the same rows as c.Is(true). NULL does not match.
func IsTrue[T any, C comparableColumn[T, bool]](c C) Condition[T] {
	return booleanCondition[T](c, equalTrue)
}

// IsFalse selects the same rows as c.Is(false). NULL does not match.
func IsFalse[T any, C comparableColumn[T, bool]](c C) Condition[T] {
	return booleanCondition[T](c, equalFalse)
}

// EqBoolLiteral compares a Boolean column with a SQL constant, like c.Is(value).
// The value appears in SQL logs. Use c.Eq(value) for driver conversion.
func EqBoolLiteral[T any, C comparableColumn[T, bool]](c C, value bool) Condition[T] {
	return booleanCondition[T](c, booleanOperator(value))
}

// booleanOperator restricts literal comparisons to the two dialect-aware operators.
func booleanOperator(value bool) string {
	if value {
		return equalTrue
	}
	return equalFalse
}

// booleanCondition accepts the same nullable and required selectors as Compare.
func booleanCondition[T any, C comparableColumn[T, bool]](c C, op string) Condition[T] {
	if missingInput(c) {
		return Condition[T]{}
	}
	model, name := c.mapping()
	return Condition[T]{model: model, left: name, op: op}
}

// Ne excludes the supplied value.
func (c Column[T, V]) Ne(value V) Condition[T] { return c.compare("<> ?", value) }

// Gt accepts values greater than the bound argument.
func (c Column[T, V]) Gt(value V) Condition[T] { return c.compare("> ?", value) }

// Gte accepts values at or above the bound argument.
func (c Column[T, V]) Gte(value V) Condition[T] { return c.compare(">= ?", value) }

// Lt accepts values less than the bound argument.
func (c Column[T, V]) Lt(value V) Condition[T] { return c.compare("< ?", value) }

// Lte accepts values at or below the bound argument.
func (c Column[T, V]) Lte(value V) Condition[T] { return c.compare("<= ?", value) }

// IsNull checks for SQL NULL without binding a nil equality operand.
func (c Column[T, V]) IsNull() Condition[T] { return c.compare("IS NULL") }

// IsNotNull selects non-null values.
func (c Column[T, V]) IsNotNull() Condition[T] { return c.compare("IS NOT NULL") }

// Between includes both endpoints.
func (c Column[T, V]) Between(a, b V) Condition[T] { return c.compare("BETWEEN ? AND ?", a, b) }

// In matches any supplied value. An empty list matches no rows.
func (c Column[T, V]) In(values ...V) Condition[T] { return c.compare("IN ?", values...) }

// NotIn excludes supplied values. An empty list cannot authorize a write.
func (c Column[T, V]) NotIn(values ...V) Condition[T] {
	return c.compare("NOT IN ?", values...)
}

// compare snapshots the operands before the caller can reuse an IN list.
func (c Column[T, V]) compare(op string, values ...V) Condition[T] {
	if len(values) == 1 {
		return Condition[T]{model: c.model, left: c.name, op: op, args: singleOperand(c.argument(values[0]))}
	}
	args := make([]any, len(values))
	// Only a concrete type guarantees that later operands use the same encoder.
	if len(values) > 1 && reflect.TypeFor[V]().Kind() != reflect.Interface && plainArgument(values[0]) && !c.serialized() {
		for i, value := range values {
			args[i] = value
		}
	} else {
		for i, value := range values {
			args[i] = c.argument(value)
		}
	}
	return Condition[T]{model: c.model, left: c.name, op: op, args: args}
}

// Boolean operands have only two possible bindings. These immutable slices never
// contain caller data and have no spare capacity for a later predicate to reuse.
var (
	trueOperand  = []any{true}
	falseOperand = []any{false}
)

// singleOperand shares only exact booleans after the column applies its encoding rules.
func singleOperand(value any) []any {
	if bit, ok := value.(bool); ok {
		if bit {
			return trueOperand
		}
		return falseOperand
	}
	return []any{value}
}

// serialized checks the current mapping before bypassing storage conversion.
func (c Column[T, V]) serialized() bool {
	return c.model != nil && len(c.model.Storage) > 0 && c.model.Storage[c.name].serialized()
}

// argument retains pointer-only encoders when callers supply ordinary values.
// Leave conversion to database/sql so errors surface when the statement runs.
func (c Column[T, V]) argument(value V) any {
	if c.serialized() {
		return serializedArgument(value)
	}
	if plainArgument(value) {
		return value
	}
	if c.pointer {
		return pointerArgument(value)
	}
	if _, ok := any((*V)(nil)).(fieldCodec); ok {
		return typedArgument(scannedArgument(value))
	}
	return typedArgument(value)
}

// pointerArgument preserves the model field's encoder for predicates, assignments and report defaults.
func pointerArgument[V any](value V) any {
	if _, ok := any((*V)(nil)).(driver.Valuer); ok {
		// The new pointer owns the scalar. Byte slices and SQL null wrappers can still share their payload.
		ptr := new(value)
		switch reflect.TypeFor[V]().Kind() {
		case reflect.Slice, reflect.Struct:
			return typedArgument(ptr)
		}
		return ptr
	}
	return typedArgument(value)
}

// typedArgument freezes nullable scalar inputs without evaluating application valuers.
func typedArgument(value any) any {
	// Generated nullable IDs use int64. Preserve their pointer type without reflection.
	if id, ok := value.(*int64); ok && id != nil {
		return new(*id)
	}
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Slice {
		return ownBuffer(value)
	}
	// Standard SQL nullable values can wrap named byte slices. Preserve the
	// wrapper so a report can still select the source column's encoder.
	if v.Kind() == reflect.Struct && sqlNullable(v.Type()) {
		return cloneNullable(v).Interface()
	}
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return value
	}
	elem := v.Elem()
	kind := elem.Kind()
	switch {
	case kind >= reflect.Bool && kind <= reflect.Float64, kind == reflect.String, elem.Type() == reflect.TypeFor[time.Time]():
	case kind == reflect.Struct && sqlNullable(elem.Type()):
		elem = cloneNullable(elem)
	case kind == reflect.Slice && elem.Type().Elem().Kind() == reflect.Uint8:
		elem = reflect.ValueOf(ownBuffer(elem.Interface()))
	default:
		// A custom type can own state that is unsafe to copy, such as a mutex.
		return value
	}
	ptr := reflect.New(elem.Type())
	ptr.Elem().Set(elem)
	return ptr.Convert(v.Type()).Interface()
}

// sqlNullable confines structural copying to the standard library's Null types.
// Application valuers may contain synchronization state and must stay opaque.
func sqlNullable(t reflect.Type) bool {
	return t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null") && t.NumField() == 2 && t.Field(1).Name == "Valid"
}

// cloneNullable keeps the validity flag and snapshots mutable payloads without
// invoking Value, which could fail or encode the comparison prematurely.
func cloneNullable(v reflect.Value) reflect.Value {
	field := v.Field(0)
	if field.Kind() != reflect.Slice && field.Kind() != reflect.Pointer {
		return v
	}
	out := reflect.New(v.Type()).Elem()
	out.Set(v)
	out.Field(0).Set(reflect.ValueOf(typedArgument(field.Interface())))
	return out
}

// Like matches a text pattern using the database's wildcard and collation rules.
func (c TextColumn[T, V]) Like(pattern V) Condition[T] {
	return c.compare("LIKE ?", pattern)
}

// NotLike excludes matching text using the same wildcard and collation rules as Like.
func (c TextColumn[T, V]) NotLike(pattern V) Condition[T] {
	return c.compare("NOT LIKE ?", pattern)
}

// Lower applies the database's case mapping.
func (c TextColumn[T, V]) Lower() TextColumn[T, V] { c.name = "LOWER(" + c.name + ")"; return c }

// Upper applies the database's uppercase mapping.
func (c TextColumn[T, V]) Upper() TextColumn[T, V] { c.name = "UPPER(" + c.name + ")"; return c }

// Trim strips surrounding spaces in the database.
func (c TextColumn[T, V]) Trim() TextColumn[T, V] { c.name = "TRIM(" + c.name + ")"; return c }

// Matches normalizes both operands with the same text functions before comparing.
func (c TextColumn[T, V]) Matches(value V) Condition[T] {
	return c.matches(value)
}

// matches applies the same text expression without losing the field's encoder.
func (c Column[T, V]) matches(value V) Condition[T] {
	leaf, ok := scalarColumn(c.name, 0)
	if !ok {
		return Condition[T]{}
	}
	pos := strings.LastIndex(c.name, leaf)
	return c.compare("= "+c.name[:pos]+"?"+c.name[pos+len(leaf):], value)
}

// Coalesce uses another mapped value when the first column is null.
func (c NullableColumn[T, V]) Coalesce(other valueColumn[T, V]) Column[T, V] {
	if missingInput(other) {
		return Column[T, V]{}
	}
	fallback := other.scalar()
	if c.model != fallback.model {
		return Column[T, V]{}
	}
	fallback.name = "COALESCE(" + c.name + "," + fallback.name + ")"
	return fallback
}

// Operator restricts column comparisons to supported SQL operators.
type Operator uint8

const (
	// EQ requires equal values.
	EQ Operator = iota + 1
	// NE requires distinct non-null values.
	NE
	// LT selects smaller values.
	LT
	// LE includes equal and smaller values.
	LE
	// GT selects greater values.
	GT
	// GE includes equal and greater values.
	GE
)

// comparableColumn allows a nullable field to compare against its non-null counterpart.
type comparableColumn[T, V any] interface {
	column[T]
	Compare(Operator, comparableColumn[T, V]) Condition[T]
}

var comparisonOps = [...]string{"", "=", "<>", "<", "<=", ">", ">="}

// Compare compares columns of the same model and underlying value type.
func (a Column[T, V]) Compare(op Operator, other comparableColumn[T, V]) Condition[T] {
	right := columnName(a.model, other)
	if op == 0 || int(op) >= len(comparisonOps) || right == "" {
		return Condition[T]{}
	}
	return Condition[T]{model: a.model, left: a.name, op: comparisonOps[op], right: right}
}

// Filter requires all supplied conditions and keeps earlier filters and visibility rules.
func (q Query[T]) Filter(conditions ...Condition[T]) Query[T] {
	applyConditions(&q, conditions)
	return q
}

// applyConditions updates a private query copy so wrappers can avoid copying it again.
func applyConditions[T any](q *Query[T], conditions []Condition[T]) {
	if len(conditions) == 0 {
		return
	}
	// An ignored exclusion can leave a zero-length buffer shared with sibling queries.
	compact := len(conditions) == 1 && q.plans != nil && q.filters == nil && !q.single.present() && q.prefix == nil
	if !compact {
		reserveFilters(q, len(conditions))
	}
	for _, c := range conditions {
		if c.model == nil || q.model != c.model {
			q.err = errColumn
			return
		}
		nullCheck := (c.op == "IS NULL" || c.op == "IS NOT NULL") && validIdentifier(c.left)
		if !nullCheck && q.model.transformed(c.left) {
			q.err = errStoredExpression
			return
		}
		if c.source != nil {
			test, err := c.source.compileCondition(q.db, q.model.Columns, c.left, c.right)
			if err != nil {
				q.err = err
				return
			}
			q.filters = append(q.filters, test)
		} else if c.right != "" {
			*q = whereColumn(*q, c.left, c.op, c.right)
		} else if !validIdentifier(c.left) || strings.Contains(c.op, "(") {
			*q = expressionWhere(*q, c)
		} else if len(c.args) == 0 && (c.op == "IN ?" || c.op == "NOT IN ?") {
			*q = ownedSet(*q, c.left, nil, c.op == "NOT IN ?")
		} else {
			if compact && c.op == "= ?" && len(c.args) == 1 {
				q.single = equalityFilter{column: c.left, args: (*[1]any)(c.args)}
				return
			}
			if compact && len(c.args) == 0 {
				if term := q.plans.booleanFilter(c.left, c.op); term != nil {
					q.filters = term
					return
				}
			}
			q.filters = append(q.filters, predicate{column: c.left, op: c.op, args: c.args})
		}
	}
	// Empty exclusions can leave an otherwise full prefix without a tail.
	if len(q.filters) == 0 && q.prefix != nil {
		q.filters, q.prefix = q.prefix.terms, q.prefix.previous
	}
}

// Filter preserves generated relationship methods on filtered queries.
func (b Bound[T, K, Q]) Filter(c ...Condition[T]) Q {
	applyConditions(&b.Query, c)
	return b.wrap(b)
}

// Filter constrains eager loads without changing the parent selection.
func (p Path[P, C]) Filter(c ...Condition[C]) Path[P, C] {
	p = p.scoped()
	for _, condition := range c {
		if condition.source != nil && p.child.db.cfg == nil {
			p.child.db = condition.source.conditionSession()
		}
	}
	applyConditions(&p.child, c)
	return p
}

// Filter retains the read and insert restrictions on append-only queries.
func (a AppendQuery[T]) Filter(c ...Condition[T]) AppendQuery[T] {
	applyConditions(&a.q, c)
	return a
}

// Filter preserves filtered cleanup on explicitly keyless mappings.
func (k KeylessQuery[T]) Filter(c ...Condition[T]) KeylessQuery[T] {
	applyConditions(&k.q, c)
	return k
}

// Ordering carries the model and direction of one sort expression.
type Ordering[T any] struct {
	model       *Model[T]
	expr, nulls string
	desc        bool
}

// Asc sorts a column from lowest to highest.
func (c Column[T, V]) Asc() Ordering[T] { return Ordering[T]{model: c.model, expr: c.name} }

// Desc sorts a column from highest to lowest.
func (c Column[T, V]) Desc() Ordering[T] {
	return Ordering[T]{model: c.model, expr: c.name, desc: true}
}

// NullsFirst puts missing values ahead of present values on every dialect.
func (o Ordering[T]) NullsFirst() Ordering[T] { o.nulls = " NULLS FIRST"; return o }

// NullsLast puts missing values after present values on every dialect.
func (o Ordering[T]) NullsLast() Ordering[T] { o.nulls = " NULLS LAST"; return o }

// Sort appends typed sort keys in priority order.
func (q Query[T]) Sort(keys ...Ordering[T]) Query[T] {
	for _, o := range keys {
		if q.model.transformed(o.expr) {
			q.err = errStoredExpression
			return q
		}
		if o.model == nil || o.model != q.model || !mappedScalar(o.expr, q.model.Columns) {
			q.err = errColumn
			return q
		}
		if q.order != "" {
			q.order += ","
		}
		q.order += o.expr
		if o.desc {
			q.order += " DESC"
		}
		q.order += o.nulls
	}
	return q
}

// Sort retains generated methods after ordering the query.
func (b Bound[T, K, Q]) Sort(keys ...Ordering[T]) Q { return b.next(b.Query.Sort(keys...)) }

// Sort orders children within each eager-loaded collection.
func (p Path[P, C]) Sort(keys ...Ordering[C]) Path[P, C] {
	p = p.scoped()
	p.child = p.child.Sort(keys...)
	return p
}

// Sort orders append-only entries without assuming a primary key.
func (a AppendQuery[T]) Sort(keys ...Ordering[T]) AppendQuery[T] { a.q = a.q.Sort(keys...); return a }

// reportFieldName checks pointer identity so a similarly shaped struct cannot supply an alias.
func reportFieldName(report, field any) string {
	if v := reflect.ValueOf(report); v.Kind() == reflect.Pointer && !v.IsNil() && v.Elem().Kind() == reflect.Struct {
		v = v.Elem()
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() && v.Field(i).Addr().Interface() == field {
				return v.Type().Field(i).Name
			}
		}
	}
	return ""
}

// Like compares present strings against the database's pattern syntax.
func (c NullableTextColumn[T, V]) Like(pattern V) Condition[T] { return c.compare("LIKE ?", pattern) }

// NotLike excludes matching strings and leaves NULL unmatched.
func (c NullableTextColumn[T, V]) NotLike(pattern V) Condition[T] {
	return c.compare("NOT LIKE ?", pattern)
}

// Trim removes surrounding spaces without replacing NULL.
func (c NullableTextColumn[T, V]) Trim() NullableTextColumn[T, V] {
	c.name = "TRIM(" + c.name + ")"
	return c
}

// Lower uses database case mapping and preserves NULL.
func (c NullableTextColumn[T, V]) Lower() NullableTextColumn[T, V] {
	c.name = "LOWER(" + c.name + ")"
	return c
}

// Upper uses database case mapping and preserves NULL.
func (c NullableTextColumn[T, V]) Upper() NullableTextColumn[T, V] {
	c.name = "UPPER(" + c.name + ")"
	return c
}

// Matches applies the same transformations to the bound text and the nullable expression.
func (c NullableTextColumn[T, V]) Matches(value V) Condition[T] {
	return c.matches(value)
}

// Or groups two alternatives so later filters apply to both branches.
func (c Condition[T]) Or(other Condition[T]) Condition[T] {
	return Condition[T]{model: c.model, source: conditionPair[T]{left: c, right: other}}
}

// And keeps a conjunction together when it forms one side of an Or.
func (c Condition[T]) And(other Condition[T]) Condition[T] {
	return Condition[T]{model: c.model, source: conditionPair[T]{left: c, right: other, and: true}}
}

// conditionPair preserves the caller's grouping until the owning query supplies its session.
type conditionPair[T any] struct {
	left, right Condition[T]
	and         bool
}

// conditionSession lets a child path inherit the first subquery session. Compilation checks both.
func (p conditionPair[T]) conditionSession() DB {
	if p.left.source != nil {
		if db := p.left.source.conditionSession(); db.cfg != nil {
			return db
		}
	}
	if p.right.source != nil {
		return p.right.source.conditionSession()
	}
	return DB{}
}

// compileCondition groups mixed operators without nesting SQL for each repeated term.
func (p conditionPair[T]) compileCondition(db DB, _ []string, _, _ string) (predicate, error) {
	groups, err := p.branches(p.left.model.Query(db), nil)
	if err != nil {
		return predicate{}, err
	}
	if len(groups) == 0 {
		return predicate{op: "empty"}, nil
	}
	if membership, ok := tupleMembership(groups); ok {
		return membership, nil
	}
	return groupPredicate(groups, false), nil
}

// branches collects each alternative in SQL order without skipping subquery validation.
func (p conditionPair[T]) branches(q Query[T], groups [][]predicate) ([][]predicate, error) {
	if p.and {
		terms, err := p.terms(q, nil)
		if err != nil {
			return nil, err
		}
		return append(groups, terms), nil
	}
	for _, c := range [...]Condition[T]{p.left, p.right} {
		if child, ok := c.source.(conditionPair[T]); ok {
			var err error
			groups, err = child.branches(q, groups)
			if err != nil {
				return nil, err
			}
			continue
		}
		part := q.Filter(c)
		if part.err != nil {
			return nil, part.err
		}
		if !part.filtered() {
			return nil, errors.New("expected filtered branches from the same unpaged root")
		}
		if terms := predicates(part); !literalEmpty(terms) {
			groups = append(groups, terms)
		}
	}
	return groups, nil
}

// terms preserves parentheses around OR and rejects even nested empty conjunctions.
func (p conditionPair[T]) terms(q Query[T], dst []predicate) ([]predicate, error) {
	start := len(dst)
	if start == 0 && p.left.source == nil && p.right.source == nil {
		part := q.Filter(p.left, p.right)
		if part.err != nil {
			return nil, part.err
		}
		dst = predicates(part)
	} else {
		for _, c := range [...]Condition[T]{p.left, p.right} {
			if child, ok := c.source.(conditionPair[T]); ok && child.and {
				var err error
				dst, err = child.terms(q, dst)
				if err != nil {
					return nil, err
				}
				continue
			}
			part := q.Filter(c)
			if part.err != nil {
				return nil, part.err
			}
			dst = append(dst, predicates(part)...)
		}
	}
	if len(dst) == start {
		return nil, errors.New("empty conjunction cannot restrict a query")
	}
	return dst, nil
}

// tupleMembership reuses the composite-key compiler when every branch compares the same columns.
// These are correlated values. Separate IN lists would also select crossed pairs.
func tupleMembership(groups [][]predicate) (predicate, bool) {
	if len(groups) < 2 || len(groups[0]) < 2 {
		return predicate{}, false
	}
	columns := make([]string, 0, len(groups[0]))
	for _, term := range groups[0] {
		if slices.Contains(columns, term.column) {
			return predicate{}, false
		}
		columns = append(columns, term.column)
	}
	for _, group := range groups {
		if len(group) != len(columns) {
			return predicate{}, false
		}
		for i, p := range group {
			if p.compile != nil || p.column != columns[i] || p.op != "= ?" || len(p.args) != 1 {
				return predicate{}, false
			}
		}
	}
	values := make([]any, 0, len(groups)*len(columns))
	for _, group := range groups {
		for _, p := range group {
			values = append(values, p.args[0])
		}
	}
	return keyTuples(columns, values), true
}
