// Package pgcount connects an optional PostgreSQL driver to the ORM without requiring it in every app.
package pgcount

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"
)

// Adapter limits the native path to a known driver. The adapter must also verify
// the actual connection because a connector can advertise a wrapped driver.
type Adapter struct {
	Driver driver.Driver
	Count  func(context.Context, *sql.DB, string, bool) (int64, error)
}

// Registered lets the pgx integration enable native counts during package initialization.
var Registered atomic.Pointer[Adapter]
