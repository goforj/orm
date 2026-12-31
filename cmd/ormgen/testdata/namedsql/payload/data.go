// Package payload owns a JSON type shared by several application packages.
package payload

import "encoding/json"

// Data distinguishes an explicit JSON null from a missing SQL value.
type Data = json.RawMessage

// Office is a value type that needs a pointer for the missing side of a join.
type Office struct{ City string }
