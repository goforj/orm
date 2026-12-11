.PHONY: test test-race test-postgres test-mysql vet security generate check-generated

test:
	go test ./...

test-race:
	go test -race ./...

test-postgres:
	./scripts/test-postgres

test-mysql:
	./scripts/test-mysql

vet:
	go vet ./...

security:
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

generate:
	./scripts/generate

check-generated: generate
	git diff --exit-code -- README.md examples internal/testapp/models
