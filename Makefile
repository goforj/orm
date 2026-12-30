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
	python3 -B scripts/test_readme.py
	go -C benchmarks test -count=1 ./contract
	python3 scripts/check-query-docs.py
	git diff --exit-code -- README.md gorm/README.md \
		docs/models.md docs/queries.md docs/writes.md docs/sql.md docs/testing.md \
		gorm/examples gorm/internal/testapp/models dashboard benchmarks/models/blog benchmarks/models/ent \
		benchmarks/models/extended/namedsql benchmarks/models/extended/sqlcgen integration/catalog integration/examples

.PHONY: example
example:
	go -C integration run ./examples/quickstart

.PHONY: bench bench-compare
bench:
	go -C benchmarks run ./cmd/bench isolated

bench-compare:
	@test -n "$$BASE" || { echo 'Usage: make bench-compare BASE=<git-revision>'; exit 1; }
	go -C benchmarks run ./cmd/bench isolated --base "$$BASE" --current "$$CURRENT"

.PHONY: coverage check-dx parity bench-regression release-check

coverage:
	go -C benchmarks test -count=1 ./contract -run '^TestInventory$$' -args -write

check-dx:
	go -C benchmarks test -count=1 ./contract
	python3 scripts/check-query-docs.py
	./scripts/test-native-app

parity:
	go -C benchmarks test -count=1 ./contract
	python3 -B scripts/test_parity.py
	python3 -B scripts/parity.py

.PHONY: test-databases test-mariadb
test-databases:
	python3 -B scripts/test_parity.py
	$(MAKE) test-postgres test-mysql test-mariadb

test-mariadb:
	./scripts/test-mysql --mariadb

bench-regression:
	@test -n "$$BASE" || { echo 'Usage: make bench-regression BASE=<git-revision>'; exit 1; }
	SAMPLES="$${SAMPLES:-10}" go -C benchmarks run ./cmd/bench isolated --check --base "$$BASE" --current "$$CURRENT"

release-check:
	@test -n "$$BASE" || { echo 'Usage: make release-check BASE=<git-revision>'; exit 1; }
	$(MAKE) check-generated check-dx vet test-race security
	./scripts/test-native-modules
	go -C benchmarks test ./internal/isolated
	$(MAKE) test-databases
	$(MAKE) bench-regression

.PHONY: bench-model-compare
bench-model-compare:
	@test -n "$$CASES" || { echo 'Usage: make bench-model-compare CASES=postgres/count/bun,mysql/insert/bun'; exit 1; }
	go -C benchmarks test -v -count=1 -timeout=45m -run '^TestModelComparison$$' ./internal/models -args -compare "$$CASES"

.PHONY: benchmark-models benchmark-supplement
benchmark-models:
	go -C benchmarks run ./cmd/bench models --update $(if $(DOCS_DIR),"$(DOCS_DIR)")
	$(MAKE) benchmark-supplement

benchmark-supplement:
	go -C benchmarks run ./cmd/bench supplement "$(if $(DOCS_DIR),$(DOCS_DIR),../goforj-docs)/benchmarks/models" $(if $(HISTORY),--history "$(HISTORY)")
