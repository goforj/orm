# Module boundaries

The native ORM uses generic methods for typed reports, joins and related inserts. The core, plugins, integration suite and benchmarks require Go 1.27. Use Go 1.27 or newer for repository-wide commands. The standalone generator and GORM adapter still build with Go 1.26. Generator tests compile native apps against this checkout, so run them with Go 1.27. A root tag publishes only the root module. Run commands below from the repository root.

| Directory | Purpose | Tag convention |
|---|---|---|
| `.` | Standard library runtime and dashboard example | `vX.Y.Z` |
| `cmd/ormgen` | Generator and database drivers | `cmd/ormgen/vX.Y.Z` |
| `gorm` | GORM compatibility | `gorm/vX.Y.Z` |
| `plugins/dberrors` | Optional driver error classification, imports go-sql-driver/mysql | `plugins/dberrors/vX.Y.Z` |
| `plugins/gormbridge` | Share a GORM pool or transaction during migration | `plugins/gormbridge/vX.Y.Z` |
| `plugins/otel` | Optional tracer | `plugins/otel/vX.Y.Z` |
| `plugins/pgx` | [Repeated Boolean counts on PostgreSQL](SESSIONS.md#count-boolean-values-with-pgx) | `plugins/pgx/vX.Y.Z` |
| `plugins/prometheus` | Optional metrics | `plugins/prometheus/vX.Y.Z` |
| `integration` | SQL drivers, catalog and sqlc tests | Test only |
| `benchmarks` | GORM, GoForj, SQL and native comparisons | Test only |
| `benchmarks/models` | Six clients on four database engines | Test only |
| `benchmarks/models/extended` | SQLite batches, relations, generated SQL and pooled queries | Test only |
| `benchmarks/models/alternatives` | SQLite reads with sqlx, Bob and XORM | Test only |

The CLI remains installable independently. Local relative replacements let sibling modules test this checkout. A consumer ignores replacements inside dependencies. For local plugin development add a replacement for the core and one for the selected plugin in the application. For a released plugin, use `go get goforj.dev/orm/plugins/otel@v0.4.0` without replacements.

```sh
go mod edit -require=goforj.dev/orm/plugins/otel@v0.0.0 \
  -replace="goforj.dev/orm/plugins/otel=$repo/plugins/otel"
```

Run `make vet test-race check-generated`, `make test-postgres test-mysql`, `make security`, `./scripts/test-native-app` and `./scripts/test-native-modules`.
The module test uses a temporary file proxy and an empty module cache. It installs `ormgen`, generates a SQLite application and runs its tests without local replacements. The application loads nested relationships across pages and shares a transaction with sqlc. Separate consumers check the dependencies of the core, GORM adapter and each plugin. The local `v0.0.0` archives exist only for this test.

For a release, run `./scripts/check-module-release . "$version"` first. It checks the module and prints a candidate tag without publishing. After the core is independently available, update the root requirement in each plugin and the local integration and comparison modules. Preserve the relative replacements. Run the preflight separately for each plugin. The checker rejects test-only modules and placeholder core versions, then tests each plugin in a disposable copy against its published dependency. Check `cmd/ormgen` and `gorm` independently. Pin the published GORM compatibility and bridge versions in the benchmarks module.

After an authorized release, verify each exact module version with `GOWORK=off go list -m -json "$module@$version"` outside the checkout and install it in a clean consumer. Verify the resolved module path, version and absence of replacements. Do not infer nested module availability from a root release.

## Releasing model SQL

Check the core and generator separately. The `Tagged` walkthrough runs on the published v0.14.0 core. The fix for NULL scanner fields on optional embedded models lives in the core. Run the [generated application](cmd/ormgen/named_sql_app_test.go) against the candidate core before recommending that behavior to users.

Install sqlc v1.31.1 and run `./scripts/check-module-release cmd/ormgen "$version"` and `./scripts/test-native-modules`. The clean consumer builds and runs the SQL example with both supported filenames. Publish the generator under its own `cmd/ormgen/vX.Y.Z` tag. Verify the published tool against both `account.sql` and `accounts.sql` in separate packages. Run `sync` twice, then `sync -check`. Confirm the generated `Tagged(7, "gold").All(ctx)` compiles and returns the same accounts as the checked-in example.

Update GoForj’s [managed generator pin](https://github.com/goforj/goforj/blob/main/internal/ormtool/ormtool.go) after the tag is available. Exercise generation on save and a clean build with the same model package before recommending the new syntax in managed projects. A local `go install` leaves the managed pin unchanged.
