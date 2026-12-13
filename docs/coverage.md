# ORM capability coverage

This report lists the behaviors in the [inventory](capabilities.csv). Read the [design rules](../DESIGN.md) and [GORM comparison](gorm-queries.md) before migrating. Run `make coverage` to regenerate it.

| Behaviors | Native | Partial | Explicit SQL | Missing | Excluded |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 167 | 148 | 6 | 6 | 3 | 4 |

21 rows link to direct comparisons and 33 to benchmarks. Links identify source code. They do not certify a passing run or support on every database. Empty cells indicate no separate evidence of that kind. Each example runs inside a cookbook test.

## Models

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Start a typed model query | native | [models](../integration/cookbook_test.go#L40) | [ColumnOptIn](../cmd/ormgen/existing_test.go#L212) | | |
| Resolve a table through the session | native | | [Routes](../integration/db_test.go#L48) | | |
| Generate integer identities from schema metadata | native | | [NativeKeys](../cmd/ormgen/catalog_app_test.go#L239) | | |
| Retain caller assigned keys | native | | [AssignedKeys](../integration/catalog_test.go#L245) | | |
| Look up a compound primary key | native | [composite](../integration/cookbook_test.go#L618) | [ScalarBinding](../integration/catalog_test.go#L259) | | |
| Map existing fields and local scalar types | native | | [ExistingModels](../cmd/ormgen/existing_test.go#L18) | | |
| Preserve a named string key through generation | native | | [StringKeys](../cmd/ormgen/string_keys_test.go#L19) | | |
| Append records without inventing an identity | native | [appendonly](../integration/cookbook_test.go#L786) | [AppendOnly](../integration/append_test.go#L44) | | |
| Remove matching duplicates with a keyless mapping | native | [cleanup](../integration/cookbook_test.go#L802) | [KeylessCleanup](../integration/append_test.go#L136) | | |
| Use flat mapped fields for embedded application data | partial | | [ExistingScalarValidation](../cmd/ormgen/existing_test.go#L82) | | |

## Predicates

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Reuse a scoped query without changing its parent | native | [scope](../integration/cookbook_test.go#L49) | [ScopeIsolation](../integration/db_test.go#L326) | | |
| Combine AND and OR with ranges and patterns | native | [predicates](../integration/cookbook_test.go#L95) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [FilterSyntax](../benchmarks/columns_test.go#L40) |
| Negate a group without escaping its scope | native | | [WhereNot](../integration/filter_test.go#L136) | | |
| Exclude text patterns before loading a graph | native | [public](../integration/cookbook_test.go#L214) | [TypedGraphBudget](../benchmarks/columns_test.go#L74) | | [TypedGraph](../benchmarks/columns_test.go#L89) |
| Compare columns and normalize text | native | [expressions](../integration/cookbook_test.go#L108) | [MappedExpressions](../integration/expression_test.go#L12) | | |
| Bind values separately from mapped expressions | native | | [ScalarExpressions](../expression_test.go#L10) | | |
| Keep empty exclusion lists from authorizing writes | native | | [EmptyExclusion](../integration/filter_test.go#L13) | | |
| Filter by pairs of keys | native | | [KeyPairs](../integration/filter_test.go#L42) | | [NativeKeyLists](../integration/filter_test.go#L69) |
| Reject a foreign model or session in a subquery | native | | [TypedMembership](../expression_test.go#L155) | | |

## Retrieval

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Read a record by key | native | [key](../integration/cookbook_test.go#L59) | [ColumnReads](../benchmarks/shapes_test.go#L347) | [ColumnReads](../benchmarks/shapes_test.go#L347) | [Dispatch](../benchmarks/isolated/workload_test.go#L153) |
| Choose the first or last record by explicit ordering | native | [first](../integration/cookbook_test.go#L66) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | |
| Fetch a sorted set of IDs | native | [ids](../integration/cookbook_test.go#L73) | [KeyListValidation](../binding_test.go#L63) | | [NativeKeyLists](../integration/filter_test.go#L69) |
| Test existence without returning a record | native | [exists](../integration/cookbook_test.go#L81) | | [WriteParity](../benchmarks/shapes_test.go#L422) | |
| Stream one row at a time | native | [each](../integration/cookbook_test.go#L153) | [EachBindingOwnership](../integration/read_test.go#L223) | | |
| Read bounded batches | native | [batches](../integration/cookbook_test.go#L163) | [NativeCursors](../integration/cursor_test.go#L18) | | [NativeBatches](../integration/cursor_test.go#L218) |
| Read one typed value | native | [value](../integration/cookbook_test.go#L298) | [ColumnReads](../benchmarks/shapes_test.go#L347) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |
| Read a single column | native | [pluck](../integration/cookbook_test.go#L305) | [ColumnReads](../benchmarks/shapes_test.go#L347) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |
| Remove duplicate values | native | [distinct](../integration/cookbook_test.go#L312) | [ColumnReads](../benchmarks/shapes_test.go#L347) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |

## Selection

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Project a subset into a report | native | [project](../integration/cookbook_test.go#L272) | [CookbookReads](../integration/cookbook_test.go#L15) | | [ProjectionScan](../benchmarks/report_test.go#L147) |
| Discard partial reports on conversion or callback failure | native | | [ScanAtomic](../integration/scan_test.go#L154) | | |
| Reject invalid aliases and mismatched report types | native | | [ScanErrors](../integration/scan_test.go#L109) | | |
| Alias a computed field and bind a fallback | native | [alias](../integration/cookbook_test.go#L283) | [ComputedFields](../integration/expression_test.go#L69) | | |
| Project a computed field under its original mapped name | native | | [ReportBinding](../integration/scan_test.go#L182) | | |
| Read a computed scalar directly or as a subquery | native | | [ExpressionReads](../integration/expression_test.go#L116) | | |
| Read the first typed report row and preserve a zero limit | native | | [ScanAtomic](../integration/scan_test.go#L154) | | |
| Use an explicit result instead of a dynamic exclusion list | partial | | [Reports](../integration/report_test.go#L15) | | |
| Use a scan callback for caller controlled cursor access | partial | | [EachBindingOwnership](../integration/read_test.go#L223) | | |

## Ordering

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Order by fallback values and break ties | native | [nullorder](../integration/cookbook_test.go#L119) | [ComputedFields](../integration/expression_test.go#L69) | | |
| Set null placement across dialects | native | | [ScalarExpressions](../expression_test.go#L10) | | |

## Pagination

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Page by offset with a total count | native | [page](../integration/cookbook_test.go#L134) | [Pages](../integration/read_test.go#L16) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |
| Continue by the last visible key | native | [cursor](../integration/cookbook_test.go#L141) | [NativeCursors](../integration/cursor_test.go#L18) | | [NativeBatches](../integration/cursor_test.go#L218) |
| Continue with compound keys | native | | [CompoundCursor](../integration/cursor_test.go#L98) | | |
| Keep policy constraints outside cursor alternatives | native | | [ScopedPages](../integration/cursor_test.go#L257) | | |

## Aggregation

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Count rows without loading them | native | [count](../integration/cookbook_test.go#L88) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |
| Read a nullable minimum or maximum | native | [scalar](../integration/cookbook_test.go#L319) | [ComputedFields](../integration/expression_test.go#L69) | [ColumnReads](../benchmarks/shapes_test.go#L347) | |
| Return a single pointer for nullable extrema on empty and mixed inputs | native | | [ExpressionReads](../integration/expression_test.go#L116) | | |
| Reject incompatible inferred aggregate destinations | native | | [ReportBinding](../integration/scan_test.go#L182) | | |
| Bind named nullable measures for empty and all-null groups | native | | [GroupedReport](../integration/group_test.go#L16) | | |
| Count distinct non-null owners | native | [nullagg](../integration/cookbook_test.go#L326) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | |
| Rank groups and filter by count | native | [rank](../integration/cookbook_test.go#L373) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [GroupedReport](../benchmarks/report_test.go#L60) |
| Group by more than one field | native | [multiple](../integration/cookbook_test.go#L384) | [GroupedReport](../integration/group_test.go#L16) | | |
| Count duplicate keyless rows | native | [duplicates](../integration/cookbook_test.go#L795) | [AppendReports](../integration/append_test.go#L97) | | |
| Filter and sort grouped measures by typed report fields | native | [summary](../integration/cookbook_test.go#L391) | [GroupedReport](../integration/group_test.go#L16) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [GroupedReport](../benchmarks/report_test.go#L60) |
| Compute a sum and a fractional average | native | [averages](../integration/cookbook_test.go#L589) | [GroupedReport](../integration/group_test.go#L16) | | |
| Infer the count field from a filtered path | native | [countpath](../integration/cookbook_test.go#L335) | [ScanReport](../integration/scan_test.go#L41) | | |
| Count two subsets of one path under separate aliases | native | [parent](../integration/cookbook_test.go#L346) | [CookbookReads](../integration/cookbook_test.go#L15) | | [FailureReport](../benchmarks/report_test.go#L13) |
| Test related existence without loading children | native | [presence](../integration/cookbook_test.go#L362) | [ScanReport](../integration/scan_test.go#L41) | | |
| Select a nullable maximum from a filtered path | native | [relatedagg](../integration/cookbook_test.go#L410) | [ScanReport](../integration/scan_test.go#L41) | | |
| Compute a nullable sum from a filtered path | native | | [ScanReport](../integration/scan_test.go#L41) | | |
| Compute a nullable average from a filtered path | native | | [ScanReport](../integration/scan_test.go#L41) | | |
| Select a nullable minimum from a filtered path | native | | [ScanReport](../integration/scan_test.go#L41) | | |
| Exclude hidden rows from grouped results | native | | [GroupedVisibility](../integration/group_test.go#L105) | | |

## Subqueries

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Select by a filtered column and keep eager loads | native | [membership](../integration/cookbook_test.go#L236) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [TypedWorkloads](../benchmarks/shapes_test.go#L118) |
| Filter by the absence of a relationship | native | [missing](../integration/cookbook_test.go#L207) | [RelationshipFilters](../integration/relationship_filter_test.go#L12) | | |
| Filter by the number of related rows | native | [has](../integration/cookbook_test.go#L200) | [RelationshipFilters](../integration/relationship_filter_test.go#L12) | | |
| Require a matching grandchild | native | [hasnested](../integration/cookbook_test.go#L228) | [ChildPredicates](../integration/composition_test.go#L17) | | |
| Count groups from a derived table | sql | [derived](../integration/cookbook_test.go#L850) | | | |
| Compose arbitrary correlated scalar subqueries | missing | | | | |

## Joins

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Pair matching reports on typed keys | native | [inner](../integration/cookbook_test.go#L243) | [JoinVisibility](../benchmarks/shapes_test.go#L297) | [JoinVisibility](../benchmarks/shapes_test.go#L297) | |
| Preserve unmatched and nullable right rows | native | [left](../integration/cookbook_test.go#L252) | [LeftJoinAs](../integration/left_join_test.go#L17) | [JoinVisibility](../benchmarks/shapes_test.go#L297) | |
| Scope both inputs and exclude deleted rows | native | | [LeftJoinScopes](../integration/left_join_test.go#L104) | | |
| Join a table twice with a non-equality condition | sql | [compound](../integration/cookbook_test.go#L875) | | | |
| Select distinct tuples | sql | [tuples](../integration/cookbook_test.go#L863) | | | |
| Build a full outer join with typed projections | missing | | | | |

## Advanced SQL

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Rank rows in a common table expression | sql | [window](../integration/cookbook_test.go#L825) | [WindowReport](../benchmarks/shapes_test.go#L81) | [WindowReport](../benchmarks/shapes_test.go#L81) | |
| Combine results with a union | sql | [union](../integration/cookbook_test.go#L888) | | | |
| Build a recursive common table expression | missing | | | | |
| Keep free-form clause injection outside the typed builder | excluded | | | | |
| Execute bound application SQL in a shared transaction | sql | | [SharedTransaction](../integration/sqlc_test.go#L13) | | |

## Relationships

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Declare a one-to-one relationship and its inverse | native | [inverse](../integration/cookbook_test.go#L634) | [BelongsTo](../cmd/ormgen/catalog_app_test.go#L113) | | [References](../benchmarks/reference_test.go#L37) |
| Traverse a self-reference to a finite depth | native | | [Tree](../benchmarks/tree_test.go#L207) | | [Tree](../benchmarks/tree_test.go#L241) |
| Resolve polymorphic owners with discriminator checks | native | | [RelatedKeys](../integration/returning_test.go#L155) | | |
| Map a many-to-many pivot with attributes | native | | [LabelPaths](../cmd/ormgen/catalog_app_test.go#L60) | | [Memberships](../benchmarks/membership_test.go#L258) |

## Eager loading

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Load nested and sibling relationships | native | [graph](../integration/cookbook_test.go#L174) | [GraphPages](../benchmarks/graph_test.go#L144) | | [Read](../benchmarks/isolated/reads_test.go#L234) |
| Limit filtered children per parent | native | [preload](../integration/cookbook_test.go#L191) | [ChildOrder](../integration/read_test.go#L184) | | [LimitedTags](../integration/catalog_test.go#L210) |
| Load relationships on existing owners | native | | [LoadMemberships](../benchmarks/membership_test.go#L288) | | [Memberships](../benchmarks/membership_test.go#L258) |
| Bound statements across owner batches | native | | [BatchedPaths](../integration/catalog_test.go#L150) | | [MembershipScopes](../benchmarks/membership_test.go#L450) |
| Keep reusable graph branches independent | native | | [PathBranches](../integration/scope_input_test.go#L146) | | |
| Combine visibility and paging with constrained eager loads | native | | [ScopedGraphMatrix](../integration/composition_test.go#L199) | | |

## Relationship writes

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Create a child through its parent | native | [child](../integration/cookbook_test.go#L452) | [RelatedCreate](../integration/returning_test.go#L93) | | |
| Create a single related profile | native | [profile](../integration/cookbook_test.go#L626) | [OwnerWritePolicy](../integration/returning_test.go#L217) | | |
| Attach pivot keys | native | [attach](../integration/cookbook_test.go#L605) | [Visibility](../integration/catalog_test.go#L55) | | |
| Replace the visible link set | native | [pivot](../integration/cookbook_test.go#L642) | [SingleOwnerTags](../integration/catalog_test.go#L284) | | |
| Detach and clear links | native | [detach](../integration/cookbook_test.go#L650) | [Visibility](../integration/catalog_test.go#L55) | | |
| Set a foreign key through an explicit model update | partial | | [UpdatesExplicitValues](../integration/updates_test.go#L15) | | |
| Require explicit graph writes to avoid implicit cascades | excluded | | | | |

## Inserts

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Insert rows and publish generated IDs | native | [many](../integration/cookbook_test.go#L441) | [WriteParity](../benchmarks/shapes_test.go#L422) | [WriteParity](../benchmarks/shapes_test.go#L422) | [Database](../benchmarks/crud_test.go#L60) |
| Skip ID readback for ingestion | native | [noids](../integration/cookbook_test.go#L460) | [AtomicIngestion](../benchmarks/ingestion_test.go#L204) | | [AtomicIngestion](../benchmarks/ingestion_test.go#L233) |
| Choose database defaults by typed selector | native | [defaults](../integration/cookbook_test.go#L561) | [TypedWriteOptions](../integration/updates_test.go#L207) | | |
| Read back trigger effects inside the writer transaction | native | | [StoredKeys](../integration/returning_test.go#L190) | | |
| Roll back a later chunk without publishing earlier IDs | native | | [MySQLBatchRollback](../integration/mysql_test.go#L100) | | |
| Abort a batch on a failing trigger | native | | [SQLiteBatchTrigger](../integration/sqlite_keys_test.go#L51) | | |

## Updates

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Write only selected fields including zero and NULL | native | [selected](../integration/cookbook_test.go#L470) | [UpdatesExplicitValues](../integration/updates_test.go#L15) | [QuerySemantics](../benchmarks/shapes_test.go#L216) | [SelectedUpdate](../benchmarks/shapes_test.go#L177) |
| Change one row by identity | native | [one](../integration/cookbook_test.go#L484) | [WriteParity](../benchmarks/shapes_test.go#L422) | [WriteParity](../benchmarks/shapes_test.go#L422) | |
| Apply different changes to a batch | native | [eachupdate](../integration/cookbook_test.go#L491) | [ReusableChanges](../integration/updates_test.go#L177) | | [UpdateEach](../benchmarks/update_each_test.go#L17) |
| Combine a replacement with an atomic increment | native | [increment](../integration/cookbook_test.go#L571) | [UpdatesExplicitValues](../integration/updates_test.go#L15) | | [TypedWorkloads](../benchmarks/shapes_test.go#L118) |
| Save a complete record without an implicit insert | native | [save](../integration/cookbook_test.go#L501) | [TypedHooks](../integration/edit_test.go#L181) | | |
| Check a typed revision column for stale edits | native | [cas](../integration/cookbook_test.go#L579) | [TypedWriteOptions](../integration/updates_test.go#L207) | | |
| Roll back changes when a hook vetoes the operation | native | | [UpdatesHookRollback](../integration/updates_test.go#L145) | | |

## Conflicts

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Find a visible winner or insert defaults | native | [findcreate](../integration/cookbook_test.go#L512) | [FindOrCreate](../integration/find_or_create_test.go#L14) | | |
| Initialize an absent record in Go and explicitly choose when to write | partial | | [FindOrCreate](../integration/find_or_create_test.go#L14) | | |
| Keep the first row for a unique key | native | [ignore](../integration/cookbook_test.go#L520) | [ConflictBatches](../integration/conflict_batch_test.go#L15) | | |
| Replace selected fields in a batch | native | [upsert](../integration/cookbook_test.go#L531) | [ConflictBatches](../integration/conflict_batch_test.go#L15) | | [Upsert](../integration/upsert_bench_test.go#L12) |
| Read the stored row after either branch | native | [readback](../integration/cookbook_test.go#L540) | [UpsertReturning](../integration/upsert_returning_test.go#L14) | | |
| Reject competing unique indexes atomically | native | | [CompetingIndexes](../integration/edit_test.go#L94) | | |
| Keep hidden winners out of insert and readback results | native | | [UpsertReturningVisibility](../integration/upsert_returning_test.go#L94) | | |
| Protect duplicate inserts from hidden rows | native | | [IgnoreVisibility](../integration/conflict_batch_test.go#L108) | | |
| Check competing writers on the same key | native | | [CompetingWriters](../integration/contention_test.go#L22) | | |
| Preserve trigger behavior on MySQL | native | | [MySQLConflictTriggers](../integration/contention_test.go#L294) | | |

## Deletion

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Delete a filtered record without soft deletion | native | [harddelete](../integration/cookbook_test.go#L548) | [WriteParity](../benchmarks/shapes_test.go#L422) | [WriteParity](../benchmarks/shapes_test.go#L422) | |
| Soft delete a visible row | native | [delete](../integration/cookbook_test.go#L660) | [DeletedReads](../integration/composition_test.go#L115) | | |
| Read deleted rows under the tenant policy | native | [trash](../integration/cookbook_test.go#L670) | [DeletedReads](../integration/composition_test.go#L115) | | |
| Restore selected rows | native | [restore](../integration/cookbook_test.go#L677) | [DeletedReads](../integration/composition_test.go#L115) | | |
| Keep blanket policy bypass out of unscoped reads | excluded | | | | |

## Transactions

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Roll back a nested callback with a savepoint | native | [savepoint](../integration/cookbook_test.go#L696) | [NativeContracts](../integration/db_test.go#L145) | | |
| Bind a caller-owned transaction | native | [bind](../integration/cookbook_test.go#L718) | [SharedTransaction](../integration/sqlc_test.go#L13) | | |
| Keep a prepared session inside its lifetime | native | [prepared](../integration/cookbook_test.go#L684) | [PreparedLifetime](../integration/session_test.go#L17) | | |
| Cancel a wait for a prepared statement | native | | [PrepareFailure](../integration/session_test.go#L287) | | |
| Use database/sql to pin an individual connection outside a transaction | partial | | [PoolPrepared](../integration/session_test.go#L178) | | |

## Concurrency

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Lock a queue page and skip locked rows | native | [lock](../integration/cookbook_test.go#L744) | [LockOwnership](../integration/session_test.go#L150) | | |
| Keep a lock until its caller transaction ends | native | | [LockOwnership](../integration/session_test.go#L150) | | |
| Partition work across a shared pool | native | | [MonitorTraffic](../benchmarks/traffic_test.go#L225) | | [MonitorTraffic](../benchmarks/traffic_test.go#L238) |

## Lifecycle

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Run typed callbacks in order and roll back vetoes | native | | [TypedHooks](../integration/edit_test.go#L181) | | |
| Prevent readback callbacks from publishing rejected rows | native | | [ReturningHooks](../integration/returning_test.go#L240) | | |
| Round-trip a custom stored representation through generated bindings | native | | [StringKeys](../cmd/ormgen/string_keys_test.go#L19) | | |
| Bind policy-sensitive values once | native | | [CheckedBinding](../integration/edit_test.go#L291) | | |
| Leave key management and compression formats to application codecs | excluded | | | | |

## Security

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Reject unsafe writes and incomplete conditions | native | | [ReadGuards](../integration/composition_test.go#L87) | | |
| Protect tenant boundaries during bulk updates | native | | [UpdatesVisibility](../integration/updates_test.go#L102) | | |
| Reject malformed relationship filters before writes | native | | [InvalidRelationshipFilters](../integration/relationship_filter_test.go#L67) | | |
| Reject missing and mutable binary scope inputs | native | | [BinaryScope](../integration/scope_input_test.go#L19) | | |
| Reject a disallowed route without fallback | native | | [RejectedRoute](../integration/db_test.go#L405) | | |

## Infrastructure

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Route reads to replicas and pin writer reads | native | [route](../integration/cookbook_test.go#L814) | [Routes](../integration/db_test.go#L48) | | |
| Pin a graph to one resolved reader | native | | [RoutedComposition](../integration/composition_test.go#L145) | | |
| Resolve a shard and physical table | native | | [LeftJoinScopes](../integration/left_join_test.go#L104) | | |
| Handle stale and unavailable PostgreSQL replicas | native | | [ReplicaEndpoints](../integration/session_test.go#L99) | | |
| Resolve writes once per batch | native | | [WriteRouting](../integration/edit_test.go#L337) | | |

## Observability

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Inspect a query without execution | native | [inspect](../integration/cookbook_test.go#L127) | [TypedFilter](../benchmarks/columns_test.go#L20) | | [FilterSyntax](../benchmarks/columns_test.go#L40) |
| Isolate observer failures | native | | [ObserverPanic](../observe_test.go#L10) | | |
| Export traces through the optional adapter | native | | [Observe](../plugins/otel/trace_test.go#L39) | | |
| Register metrics without global state | native | | [Registry](../plugins/prometheus/metrics_test.go#L13) | | |

## Interoperability

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Share commit and rollback with sqlc | native | | [SharedTransaction](../integration/sqlc_test.go#L13) | | |
| Borrow a GORM transaction through the optional bridge | native | | [BorrowTransaction](../benchmarks/bridge_test.go#L17) | | |
| Classify driver errors through the optional adapter | native | | [Classify](../plugins/dberrors/errors_test.go#L29) | | |

## Generation

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Detect declarations without overwriting user code | native | | [NativeDiscovery](../cmd/ormgen/native_test.go#L16) | | |
| Preview changes and fail on drift | native | | [SyncCheck](../cmd/ormgen/drift_test.go#L18) | | |
| Retire obsolete generated methods on migration | native | | [RemoveInlineQueries](../cmd/ormgen/inline_test.go#L9) | | |
| Generate typed selectors only for opted-in models | native | | [ColumnOptIn](../cmd/ormgen/existing_test.go#L212) | | |
| Keep named string and nullable selector types | native | | [ColumnBinding](../cmd/ormgen/native_test.go#L252) | | |
| Inspect nullable database metadata and text families | native | | [MySQLSchema](../cmd/ormgen/mysql_test.go#L17) | | |
| Preserve edits while removing obsolete reverse fields | native | | [OwnerMigration](../cmd/ormgen/catalog_app_test.go#L166) | | |

## Performance

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Bound allocations for ordinary typed filters | native | | [TypedFilter](../benchmarks/columns_test.go#L20) | | [FilterSyntax](../benchmarks/columns_test.go#L40) |
| Bound statement counts for nested loads | native | | [Reads](../benchmarks/isolated/reads_test.go#L259) | | [Read](../benchmarks/isolated/reads_test.go#L234) |
| Bound construction costs for nested preloads | native | | [RelationshipAllocations](../benchmarks/columns_test.go#L100) | | [Build](../benchmarks/isolated/workload_test.go#L83) |
| Check results and statement budgets for mixed workflows | native | | [Workload](../benchmarks/workload_test.go#L243) | | [Workload](../benchmarks/workload_test.go#L291) |
| Compare dispatch through a deterministic driver | native | | [Dispatch](../benchmarks/isolated/workload_test.go#L203) | | [Dispatch](../benchmarks/isolated/workload_test.go#L153) |
| Measure parallel reads and garbage collection | native | | [MonitorTraffic](../benchmarks/traffic_test.go#L225) | | [Parallel](../benchmarks/isolated/workload_test.go#L161) |
