package orm

import "unsafe"

// FieldTable gives generated selectors read-only access to a model's column bindings.
type FieldTable[T any] struct{ model *Model[T] }

// Fields preserves the identity of a mapping without publishing its mutable metadata.
func (m *Model[T]) Fields() FieldTable[T] { return FieldTable[T]{m} }

// fieldTable lets a stateless selector resolve its model without a registry.
type fieldTable[T any] interface{ ORMFields() FieldTable[T] }

// Field is a stateless generated column. B identifies the table and I encodes the
// scanner position as [position]byte. Neither type occupies storage in a selector.
type Field[T, V any, B fieldTable[T], I any] struct{ boundField[T, V, V, B, I] }

// boundField resolves a stateless selector with the model's storage type S.
type boundField[T, V, S any, B fieldTable[T], I any] struct{}

// bind resolves the type-level position in the model. Sizeof is a compiler
// intrinsic here. No array is allocated and no pointers or memory layouts are read.
func (boundField[T, V, S, B, I]) bind() boundColumn[T, V, S] {
	var table B
	var position I
	c := BindColumn[T, V](table.ORMFields().model, int(unsafe.Sizeof(position)))
	return boundColumn[T, V, S]{c.model, c.name}
}

// scalar preserves the model field type for reports and reads.
func (f boundField[T, V, S, B, I]) scalar() Column[T, S] {
	return f.bind().scalar()
}

// mapping preserves the same ownership checks as a local column.
func (f boundField[T, V, S, B, I]) mapping() (*Model[T], string) { return f.bind().mapping() }

// Eq compares this expression with a bound value of the field's Go type.
func (f boundField[T, V, S, B, I]) Eq(value V) Condition[T] { return f.bind().Eq(value) }

// Ne excludes the supplied value.
func (f boundField[T, V, S, B, I]) Ne(value V) Condition[T] { return f.bind().Ne(value) }

// Gt accepts values greater than the bound argument.
func (f boundField[T, V, S, B, I]) Gt(value V) Condition[T] { return f.bind().Gt(value) }

// Gte accepts values at or above the bound argument.
func (f boundField[T, V, S, B, I]) Gte(value V) Condition[T] { return f.bind().Gte(value) }

// Lt accepts values less than the bound argument.
func (f boundField[T, V, S, B, I]) Lt(value V) Condition[T] { return f.bind().Lt(value) }

// Lte accepts values at or below the bound argument.
func (f boundField[T, V, S, B, I]) Lte(value V) Condition[T] { return f.bind().Lte(value) }

// IsNull checks for SQL NULL without binding a nil equality operand.
func (f boundField[T, V, S, B, I]) IsNull() Condition[T] { return f.bind().IsNull() }

// IsNotNull selects non-null values.
func (f boundField[T, V, S, B, I]) IsNotNull() Condition[T] { return f.bind().IsNotNull() }

// Between includes both endpoints.
func (f boundField[T, V, S, B, I]) Between(a, b V) Condition[T] { return f.bind().Between(a, b) }

// In matches any supplied value. An empty list matches no rows.
func (f boundField[T, V, S, B, I]) In(values ...V) Condition[T] { return f.bind().In(values...) }

// NotIn excludes supplied values. An empty list cannot authorize a write.
func (f boundField[T, V, S, B, I]) NotIn(values ...V) Condition[T] {
	return f.bind().NotIn(values...)
}

// Compare compares columns of the same model and underlying value type.
func (f boundField[T, V, S, B, I]) Compare(op Operator, other comparableColumn[T, V]) Condition[T] {
	return f.bind().Compare(op, other)
}

// Asc sorts a column from lowest to highest.
func (f boundField[T, V, S, B, I]) Asc() Ordering[T] { return f.bind().Asc() }

// Desc sorts a column from highest to lowest.
func (f boundField[T, V, S, B, I]) Desc() Ordering[T] { return f.bind().Desc() }

// From binds a mapped column to a query for direct reads.
func (f Field[T, V, B, I]) From(source querySource[T]) ColumnQuery[T, V, V] {
	return f.bind().from(source)
}

// InQuery compares against one column of a filtered query in the same statement.
func (f boundField[T, V, S, B, I]) InQuery[R any, C comparableColumn[R, V]](source querySource[R], other C) Condition[T] {
	return f.bind().InQuery(source, other)
}

// Set writes an explicit value, including false, zero or an empty string.
func (f boundField[T, V, S, B, I]) Set(value V) Assignment[T] { return f.bind().Set(value) }

// TextField exposes the operations of a generated TextColumn without shared mutable state.
type TextField[T any, V ~string, B fieldTable[T], I any] struct{ Field[T, V, B, I] }

// Like matches a text pattern using the database's wildcard and collation rules.
func (f TextField[T, V, B, I]) Like(pattern V) Condition[T] {
	return TextColumn[T, V]{f.scalar()}.Like(pattern)
}

// NotLike excludes matching text using the same wildcard and collation rules as Like.
func (f TextField[T, V, B, I]) NotLike(pattern V) Condition[T] {
	return TextColumn[T, V]{f.scalar()}.NotLike(pattern)
}

// Lower applies the database's case mapping.
func (f TextField[T, V, B, I]) Lower() TextColumn[T, V] { return TextColumn[T, V]{f.scalar()}.Lower() }

// Upper applies the database's uppercase mapping.
func (f TextField[T, V, B, I]) Upper() TextColumn[T, V] { return TextColumn[T, V]{f.scalar()}.Upper() }

// Trim strips surrounding spaces in the database.
func (f TextField[T, V, B, I]) Trim() TextColumn[T, V] { return TextColumn[T, V]{f.scalar()}.Trim() }

// Matches normalizes both operands with the same text functions before comparing.
func (f TextField[T, V, B, I]) Matches(value V) Condition[T] {
	return TextColumn[T, V]{f.scalar()}.Matches(value)
}

// PointerField preserves custom pointer encoders for required columns.
type PointerField[T any, V any, B fieldTable[T], I any] struct{ boundField[T, V, *V, B, I] }

// NullableField exposes the operations of a generated NullableColumn without shared mutable state.
type NullableField[T any, V any, B fieldTable[T], I any] struct{ PointerField[T, V, B, I] }

// nullable binds the selector for operations that distinguish NULL from zero.
func (f NullableField[T, V, B, I]) nullable() NullableColumn[T, V] {
	return NullableColumn[T, V]{PointerColumn[T, V]{f.bind()}}
}

// SetNull writes SQL NULL to the selected field.
func (f NullableField[T, V, B, I]) SetNull() Assignment[T] {
	return f.nullable().SetNull()
}

// Coalesce uses another mapped value when the first column is null.
func (f NullableField[T, V, B, I]) Coalesce(other valueColumn[T, V]) Column[T, V] {
	return f.nullable().Coalesce(other)
}

// From preserves nulls in individual rows while returning a single pointer for extrema.
func (f PointerField[T, V, B, I]) From(source querySource[T]) ColumnQuery[T, *V, V] {
	return f.bind().from(source)
}

// NumberField exposes the operations of a generated NumberColumn without shared mutable state.
type NumberField[T any, V number, B fieldTable[T], I any] struct{ Field[T, V, B, I] }

// From keeps sums in the field type and averages in floating point.
func (f NumberField[T, V, B, I]) From(source querySource[T]) NumericQuery[T, V, V] {
	return NumberColumn[T, V]{f.scalar()}.From(source)
}

// Add changes a numeric column in the same statement as the other assignments.
func (f NumberField[T, V, B, I]) Add(amount int64) Assignment[T] {
	return NumberColumn[T, V]{f.scalar()}.Add(amount)
}

// NullableTextField exposes the operations of a generated NullableTextColumn without shared mutable state.
type NullableTextField[T any, V ~string, B fieldTable[T], I any] struct{ NullableField[T, V, B, I] }

// Like compares present strings against the database's pattern syntax.
func (f NullableTextField[T, V, B, I]) Like(pattern V) Condition[T] {
	return NullableTextColumn[T, V]{f.nullable()}.Like(pattern)
}

// NotLike excludes matching strings and leaves NULL unmatched.
func (f NullableTextField[T, V, B, I]) NotLike(pattern V) Condition[T] {
	return NullableTextColumn[T, V]{f.nullable()}.NotLike(pattern)
}

// Trim removes surrounding spaces without replacing NULL.
func (f NullableTextField[T, V, B, I]) Trim() NullableTextColumn[T, V] {
	return NullableTextColumn[T, V]{f.nullable()}.Trim()
}

// Lower uses database case mapping and preserves NULL.
func (f NullableTextField[T, V, B, I]) Lower() NullableTextColumn[T, V] {
	return NullableTextColumn[T, V]{f.nullable()}.Lower()
}

// Upper uses database case mapping and preserves NULL.
func (f NullableTextField[T, V, B, I]) Upper() NullableTextColumn[T, V] {
	return NullableTextColumn[T, V]{f.nullable()}.Upper()
}

// Matches applies the same transformations to the bound text and the nullable expression.
func (f NullableTextField[T, V, B, I]) Matches(value V) Condition[T] {
	return NullableTextColumn[T, V]{f.nullable()}.Matches(value)
}

// NullableNumberField exposes the operations of a generated NullableNumberColumn without shared mutable state.
type NullableNumberField[T any, V number, B fieldTable[T], I any] struct{ NullableField[T, V, B, I] }

// From preserves missing values for individual reads and skips them in aggregates.
func (f NullableNumberField[T, V, B, I]) From(source querySource[T]) NumericQuery[T, *V, V] {
	return NullableNumberColumn[T, V]{f.nullable()}.From(source)
}

// Add increments a present numeric value and preserves SQL NULL.
func (f NullableNumberField[T, V, B, I]) Add(amount int64) Assignment[T] {
	return NullableNumberColumn[T, V]{f.nullable()}.Add(amount)
}

// FloatField exposes the operations of a generated FloatColumn without shared mutable state.
type FloatField[T any, V ~float32 | ~float64, B fieldTable[T], I any] struct{ NumberField[T, V, B, I] }

// Add keeps the increment in the SQL statement, including fractional deltas.
func (f FloatField[T, V, B, I]) Add[N number](amount N) Assignment[T] {
	return FloatColumn[T, V]{NumberColumn[T, V]{f.scalar()}}.Add(amount)
}

// NullableFloatField exposes the operations of a generated NullableFloatColumn without shared mutable state.
type NullableFloatField[T any, V ~float32 | ~float64, B fieldTable[T], I any] struct {
	NullableNumberField[T, V, B, I]
}

// Add leaves SQL NULL unchanged and accepts fractional deltas.
func (f NullableFloatField[T, V, B, I]) Add[N number](amount N) Assignment[T] {
	return NullableFloatColumn[T, V]{NullableNumberColumn[T, V]{f.nullable()}}.Add(amount)
}
