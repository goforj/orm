SAMPLES ?= 5
ITERATIONS ?= 20
OUT ?= report.json

.PHONY: run test generate
run:
	GOWORK=off go run . -samples $(SAMPLES) -iterations $(ITERATIONS) -out $(OUT)

test:
	GOWORK=off go test ./...

generate:
	./generate.sh

# Measure the checkout without changing the published dependency or report.
.PHONY: bench-local
bench-local:
	@set -eu; export GOWORK=off; \
	dir=$$(mktemp -d); trap 'rm -rf "$$dir"' EXIT; \
	cp go.mod "$$dir/local.mod"; cp go.sum "$$dir/local.sum"; \
	go mod edit -modfile="$$dir/local.mod" -replace=goforj.dev/orm="$$(cd ../../.. && pwd)"; \
	go test -modfile="$$dir/local.mod" -run '^TestModelFixtures$$' -bench '^BenchmarkModelOperations$$' -benchmem -count=$(SAMPLES) .
