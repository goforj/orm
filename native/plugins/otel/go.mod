module github.com/goforj/orm/native/plugins/otel

go 1.25.0

require (
	github.com/goforj/orm/native v0.0.0
	go.opentelemetry.io/otel v1.40.0
	go.opentelemetry.io/otel/trace v1.40.0
)

require github.com/cespare/xxhash/v2 v2.3.0 // indirect

replace github.com/goforj/orm/native => ../..
