// Package scalarqueries forces the compiler to emit the scalar query methods
// that a field-only consumer should never need.
package scalarqueries

import "goforj.dev/orm"

// Queries retains the method sets through interface conversion.
var Queries = []any{orm.Query[string]{}, orm.Query[bool]{}, orm.Query[int64]{}, orm.Query[*int64]{}}
