package dashboard

import _ "embed"

// Schema creates the database used by the dashboard examples.
//
//go:embed schema.sql
var Schema string
