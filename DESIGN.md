# ORM design and coverage

Start with a [cookbook example](README.md#query-cookbook) that expresses the operation as application code. Check the [capability report](docs/coverage.md) for the behavior, its limits, and the tests that exercise it. The [GORM guide](docs/gorm-queries.md) explains differences that matter when migrating.

## Choosing an API

Start with `db.Query[Monitor]()` and use `Monitors().Name` to select a column. The session calls the existing `Monitor{}.Query(db)` constructor. A query carries its database session, visibility rules, and filters. Derive a new query when adding a predicate. Reusing the parent must leave its results unchanged.

Put each operation where a caller would look for it in autocomplete.

| Intent | Preferred expression | Why |
| --- | --- | --- |
| Exclude names | `active.Filter(m.Name.NotLike("internal-%"))` | Only text fields offer pattern matching. |
| Select enabled monitors | `monitors.Filter(orm.IsTrue(m.Enabled))` | A function can require a Boolean column without adding methods to other column types or changing generated selectors. |
| Choose a Boolean literal at runtime | `monitors.Filter(orm.EqBoolLiteral(m.Enabled, wantEnabled))` | The caller chooses where to expose a literal in SQL. Ordinary `Eq` keeps the driver's parameter conversion. |
| Read a subset | `active.Report[Card]().All(ctx)` | The result type determines the projection. |
| Transform a field | `active.Report[Label]().Field(m.Name.Trim()).All(ctx)` | The expression keeps the mapped field name. |
| Join complete models | `active.Join(ctx, m.ID, failed, c.MonitorID)` | The two queries supply the result types. |
| Count matching children | `active.Report[Overview]().WithCount(down).All(ctx)` | The path identifies both the relationship and the default result field. |
| Name a count | `active.Report[Health]().WithCount(down).All(ctx)` | After checking the conventional name, accept a single unmapped field of the exact result type. |
| Count distinct owners | `m.OwnerID.From(active).CountDistinct(ctx)` | Counting in SQL avoids a report struct and skips NULL. |
| Read a column | `c.Status.From(checks).Distinct(ctx)` | The field supplies its result type and mapped name. |
| Match related rows | `active.WhereHas(down).With(down).All(ctx)` | The same path can qualify parents and filter children. |
| Match unrelated rows | `m.ID.InQuery(failed, c.MonitorID)` | The compiler checks the model and projected type. |
| Set zero values | `q.Select(m.Enabled, m.OwnerID).Update(ctx, row)` | The caller chooses exactly which fields to write. |
| Resolve a conflict | `q.OnConflict(m.Name).Replace(m.Enabled).Upsert(ctx, rows)` | One session owns the key, change, and write. |

Use ordinary Go result structs. Let the ORM own SQL compilation, hydration, and policy enforcement. Generate only model bindings and navigation that Go cannot infer. Adding a column should not add a family of filter or sort methods. Generated files must remain formatted, documented, and stable after a second sync.

Use a generic method when the query owns the operation and the result or child type varies. For example, `page.Report(&r)` infers a result from one binding variable and `page.Report[Card]()` needs no variable. Keep count, sort and alias operations on the report. Preserve released package functions for existing callers. Review any new package function against a concrete call site.

Keep private execution helpers off `Query[T]` unless an interface requires the method. The compiler can generate wrappers for every method promoted through `Bound` into each model query, including private methods. Check the [model compilation benchmark](benchmarks/README.md#measure-model-compilation) when changing these types.

Use explicit SQL when the caller needs a database-specific expression. Bind values, identify who enforces tenant visibility, and preserve transaction ownership. Never report a raw query as support for the corresponding typed operation.

## Review query methods

The [method reference](docs/query-methods.md) lists every exported method on the generated monitor query, including promoted generic methods. `TestQuerySurface` compares the list with the compiled method set. Check whether an existing method on a column, report, path, or conflict target already owns the operation before adding another method to each model.

Use explicit field addresses when two filtered paths have the same inferred name. Inferring aliases from predicate values would make field selection depend on runtime data. Keep `Select(...).Update(ctx, model)` for fixed replacements and column assignments for arithmetic. The existing `Update` signature also accepts application-defined change structs.

Generated constructors prepare a model binding once per package. They take the caller's session on each query. A constructor must never retain a session, shard, or transaction. Regenerate with the matching runtime and generator. Earlier generated calls to `orm.Bind` remain valid.

## Recording coverage

Edit [capabilities.csv](docs/capabilities.csv) in domain order. Each row describes one observable behavior. Split a row if two parts need different classifications.

| Support | Meaning |
| --- | --- |
| native | The library provides the stated behavior directly. |
| partial | The caller still has to supply a mapped name, helper, or additional step for part of the operation. |
| sql | A test exercises explicit SQL or an external SQL client for this operation. |
| missing | The requested operation has no demonstrated implementation in this inventory. |
| excluded | The row explains why the operation belongs outside the typed API. |

Use the marker name in [cookbook_test.go](integration/cookbook_test.go) for `example`. Specify test and benchmark names without the `Test` and `Benchmark` prefixes. Enter traditional GORM method names separated by spaces in `gorm`. A mapped name documents migration intent. Only put a test in `comparison` when it exercises both clients and asserts the relevant results. A blank benchmark cell means the inventory makes no performance claim for that behavior.

Review the actual test bodies. The checker can detect missing references and unclassified examples. It cannot determine whether an assertion proves the stated behavior. Check empty results, duplicates, NULL, and effects on rows outside the requested scope. For writes, check stored values after failure as well as success.

Use other APIs to identify cases worth testing. [Eloquent relationship queries](https://laravel.com/docs/12.x/eloquent-relationships) distinguish parent selection from eager loading. [Ent](https://entgo.io/docs/eager-load/) illustrates nested traversal. [Bun](https://bun.uptrace.dev/guide/query-select.html) exposes derived tables and custom join predicates. [sqlc](https://docs.sqlc.dev/en/latest/howto/transactions.html) can share a transaction with application code. The comparison column tracks GORM only.

## Running the checks

Run these commands from the repository root with the Go versions in [MODULES.md](MODULES.md), Python 3, and the SQLite CLI. Server tests also need Docker.

| Command | Result |
| --- | --- |
| `make coverage` | Regenerates [coverage.md](docs/coverage.md) with links to the actual source lines. |
| `make check-dx` | Checks the inventory, package functions, cookbook calls, generated file budgets, and a clean generated consumer including invalid programs. |
| `make parity` | Requires each registered comparison to pass on SQLite and disposable PostgreSQL, MySQL, and MariaDB servers. A skipped database fails the check. |
| `make bench-regression BASE=origin/main` | Alternates the working tree and the specified Git revision under the same isolated harness. |
| `make release-check BASE=origin/main` | Runs the repository checks, clean installs, database suites, and historical comparison. It creates no release. |

For a release candidate, choose a distinct baseline with a compatible benchmark API. Fetch the revision first. Run timing checks on an idle machine. See [benchmark budgets](benchmarks/README.md#historical-regression-checks) for the thresholds and report files.

### Replay an integrity failure

The [nightly suite](.github/workflows/integrity.yml) runs 32 seeds on SQLite, PostgreSQL, MySQL and MariaDB with the race detector. Each seed checks record writes, membership edits, cursor pages and competing writers against stored rows. The ordinary test suite keeps its two short, fixed sequences.

Find the failing `seed-N` in the job log. Enter the number in the workflow's **Run workflow** form to replay it on all four databases, or run a single database locally. This command repeats seed 105 on SQLite.

```sh
go -C integration test . -tags=soak -race -count=1 -v -run '^TestIntegritySoak$' -args -soak-seed=105 -soak-one
```

Replace `go -C integration test .` with `./scripts/test-postgres ./integration`, `./scripts/test-mysql ./integration` or `./scripts/test-mysql --mariadb ./integration` for disposable Docker servers. A seed fixes the competing inputs. Each round can have a different winner.

## Reviewing a change

1. Add a consumer example and expected results. Link each cookbook example to exactly one inventory row. Regenerate the README with `make generate` and run `make coverage`.
2. Test invalid model, key, and field combinations in [the generated consumer](testdata/nativeapp/invalid.go.txt). Give each invalid expression its own line ending in `// reject`. Confirm the positive program still builds.
3. Check interactions with tenant policy, soft deletion, pagination, eager loads, cancellation, and transactions where relevant. The [graph matrix](integration/composition_test.go) crosses four independent choices on SQLite. Server tests exercise driver behavior separately.
4. Review every change to the [DX checks](benchmarks/contract/dx_test.go). Prefer removing an exception. Document the reason for any new one. Keep heavy adapters in their own modules.
5. Inspect statement counts and allocations for hot operations. Review the generated diff, benchmark report, and remaining partial and missing behaviors before recommending a release.

A passing check establishes the registered cases on the databases exercised by that run. It cannot establish equivalence for arbitrary query combinations or approve a change to a public API.
