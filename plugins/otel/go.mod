module goforj.dev/orm/plugins/otel

go 1.27.0

require (
	go.opentelemetry.io/otel v1.47.0
	go.opentelemetry.io/otel/trace v1.47.0
	goforj.dev/orm v0.14.1
)

require github.com/cespare/xxhash/v2 v2.3.0 // indirect

replace goforj.dev/orm => ../..
