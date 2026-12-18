// Package consumer represents application code that only reads a model field.
package consumer

import "goforj.dev/orm/dashboard"

// ID exposes a generated model without building or executing a query.
func ID(m dashboard.Monitor) int64 { return m.ID }
