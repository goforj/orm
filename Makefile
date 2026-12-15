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
	go -C benchmarks test -count=1 ./contract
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

.PHONY: test-mariadb
test-mariadb:
	./scripts/test-mysql --mariadb ./cmd/ormgen -run 'TestNativeKeys|TestMySQLSchema'
	./scripts/test-mysql --mariadb ./integration -count=1 -run 'TestCookbook|TestScan|TestPivotReport|TestGroupedReport|TestLeftJoin|TestUpsertReturning|TestMappedExpressions|TestComputedFields|TestExpressionReads|TestInferred|TestColumnAggregates|TestReadBinding|TestEmptyMembership|TestReusableNullableValues|TestNullableModelWrites|TestNativeCursors|TestBinaryCursors|TestRepeatedLoads|TestWideConditions|TestMembershipSnapshot|TestMembershipOwners|TestMembershipBeforeRead|TestColumnErgonomics|TestRecordTable'

bench-regression:
	@test -n "$$BASE" || { echo 'Usage: make bench-regression BASE=<git-revision>'; exit 1; }
	SAMPLES="$${SAMPLES:-10}" python3 -B scripts/bench.py --check --base "$$BASE" --current "$$CURRENT"

release-check:
	@test -n "$$BASE" || { echo 'Usage: make release-check BASE=<git-revision>'; exit 1; }
	$(MAKE) check-generated check-dx vet test-race security
	./scripts/test-native-modules
	python3 -B scripts/test_bench.py
	$(MAKE) test-postgres test-mysql test-mariadb parity
	$(MAKE) bench-regression
