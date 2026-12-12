package orm

// Aggregate binds a relationship calculation to a result field for ProjectWith.
type Aggregate[Q, M any] struct {
	path                    Preload[Q, M]
	function, column, field string
}

// Count puts the number of matching related records in field.
func (p Preload[Q, M]) Count(field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "COUNT", field: field}
}

// Exists puts whether any related record matches in field.
func (p Preload[Q, M]) Exists(field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "EXISTS", field: field}
}

// Sum puts the sum of a related column in field. Use a nullable field for empty groups.
func (p Preload[Q, M]) Sum(column, field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "SUM", column: column, field: field}
}

// Avg puts the average of a related column in field. Use a nullable field for empty groups.
func (p Preload[Q, M]) Avg(column, field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "AVG", column: column, field: field}
}

// Min puts the smallest related value in field. Use a nullable field for empty groups.
func (p Preload[Q, M]) Min(column, field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "MIN", column: column, field: field}
}

// Max puts the largest related value in field. Use a nullable field for empty groups.
func (p Preload[Q, M]) Max(column, field string) Aggregate[Q, M] {
	return Aggregate[Q, M]{path: p, function: "MAX", column: column, field: field}
}
