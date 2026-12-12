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
	git diff --exit-code -- gorm/README.md gorm/examples gorm/internal/testapp/models dashboard integration/catalog
