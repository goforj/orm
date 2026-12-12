# Module boundaries

Each module keeps Go 1.25. A root tag publishes only the root module. Run commands below from the repository root.

| Directory | Purpose | Tag convention |
|---|---|---|
| `.` | Existing GORM runtime and ormgen | `vX.Y.Z` |
| `native` | Standard library runtime and dashboard example | `native/vX.Y.Z` |
| `native/plugins/dberrors` | Optional driver error classification, imports go-sql-driver/mysql | `native/plugins/dberrors/vX.Y.Z` |
| `native/plugins/otel` | Optional tracer | `native/plugins/otel/vX.Y.Z` |
| `native/plugins/prometheus` | Optional metrics | `native/plugins/prometheus/vX.Y.Z` |
| `native/integration` | SQL drivers, catalog and sqlc tests | Test only |
| `benchmarks` | GORM, GoForj, SQL and native comparisons | Test only |

The root CLI remains installable independently. Local sibling requirements use `v0.0.0` and relative replacements to test this checkout. A consumer ignores replacements inside dependencies. For local plugin development add a replacement for the core and one for the selected plugin in the application. Use tagged requirements once published.

```sh
go mod edit -require=github.com/goforj/orm/native/plugins/otel@v0.0.0 \
  -replace="github.com/goforj/orm/native/plugins/otel=$repo/native/plugins/otel"
```

Run `make vet test-race check-generated`, `make test-postgres test-mysql`, `make security`, `./scripts/test-native-app` and `./scripts/test-native-modules`. The module test stages isolated archives in a disposable file proxy and builds fresh consumers with no replacement directives. These local versions provide no evidence of publication.

For a release, run `./scripts/check-module-release native "$version"` first. It checks the module and prints a candidate tag without publishing. After the core is independently available, update the native requirement in each plugin and the local integration and comparison modules. Preserve the relative replacements. Run the preflight separately for each plugin. The checker rejects test-only modules and placeholder core versions, then tests each plugin in a disposable copy against its published dependency. Check the root separately with `./scripts/check-module-release . "$version"`.

After an authorized release, verify each exact module version with `GOWORK=off go list -m -json "$module@$version"` outside the checkout and install it in a clean consumer. Verify the resolved module path, version and absence of replacements. Do not infer nested module availability from a root release.
