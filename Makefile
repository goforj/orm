.PHONY: test test-race test-postgres vet security generate check-generated

test:
	go test ./...

test-race:
	go test -race ./...

test-postgres:
	./scripts/test-postgres

vet:
	go vet ./...

security:
	go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...

generate:
	./scripts/generate

check-generated: generate
	git diff --exit-code -- README.md examples internal/testapp/models
