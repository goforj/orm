.PHONY: test test-race test-postgres test-mysql vet security generate check-generated

test:
	./scripts/modules test ./...

test-race:
	./scripts/modules test -race ./...

test-postgres:
	./scripts/test-postgres

test-mysql:
	./scripts/test-mysql

vet:
	./scripts/modules vet ./...

security:
	./scripts/modules run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

generate:
	./scripts/generate

check-generated: generate
	python3 scripts/check-query-docs.py
	git diff --exit-code -- README.md gorm/README.md gorm/examples gorm/internal/testapp/models dashboard integration/catalog

.PHONY: example
example:
	go -C integration run ./examples/quickstart

.PHONY: bench bench-compare
bench:
	python3 scripts/bench.py

bench-compare:
	@test -n "$$BASE" || { echo 'Usage: make bench-compare BASE=<git-revision>'; exit 1; }
	python3 scripts/bench.py --base "$$BASE" --current "$$CURRENT"
