# ORM capability coverage

This report lists the behaviors in the [inventory](capabilities.csv). Read the [design rules](../DESIGN.md) and [GORM comparison](gorm-queries.md) before migrating. Run `make coverage` to regenerate it.

| Behaviors | Native | Partial | Explicit SQL | Missing | Excluded |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 218 | 193 | 6 | 12 | 3 | 4 |

26 rows link to direct comparisons and 40 to benchmarks. Links identify source code. They do not certify a passing run or support on every database. Empty cells indicate no separate evidence of that kind. Each example runs inside a cookbook test.

## Models

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Start a typed model query | native | [models](../integration/cookbook_test.go#L40) | [ColumnOptIn](../cmd/ormgen/existing_test.go#L387) | | |
| Use typed columns with a session or transaction | native | | [SelectorSession](../integration/selectors_test.go#L12) | | [FilterSyntax](../benchmarks/columns_test.go#L52) |
| Resolve a table through the session | native | | [Routes](../integration/db_test.go#L61) | | |
| Generate integer identities from schema metadata | native | | [NativeKeys](../cmd/ormgen/catalog_app_test.go#L239) | | |
| Retain caller assigned keys | native | | [AssignedKeys](../integration/catalog_test.go#L277) | | |
| Look up a compound primary key | native | [composite](../integration/cookbook_test.go#L785) | [ScalarBinding](../integration/catalog_test.go#L293) | | |
| Map existing fields and local scalar types | native | | [ExistingModels](../cmd/ormgen/existing_test.go#L18) | | |
| Preserve a named string key through generation | native | | [StringKeys](../cmd/ormgen/string_keys_test.go#L19) | | |
| Append records without inventing an identity | native | [appendonly](../integration/cookbook_test.go#L963) | [AppendOnly](../integration/append_test.go#L44) | | |
| Remove matching duplicates with a keyless mapping | native | [cleanup](../integration/cookbook_test.go#L979) | [KeylessCleanup](../integration/append_test.go#L143) | | |
| Use flat mapped fields for embedded application data | partial | | [ExistingScalarValidation](../cmd/ormgen/existing_test.go#L82) | | |

## Predicates

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Compare nullable IDs without allocating pointers | native | [ownerids](../integration/cookbook_test.go#L151) | [ColumnErgonomics](../integration/query_dx_test.go#L91) | | |
| Filter a Boolean column without matching NULL | native | [boolean](../integration/cookbook_test.go#L106) | [NullableBooleanFilters](../integration/boolean_filter_test.go#L92) | | |
| Choose a Boolean literal at runtime | native | | [PostgresBooleanLiterals](../integration/postgres_boolean_test.go#L167) | | |
| Match correlated pairs without crossing keys | native | [paired](../integration/cookbook_test.go#L139) | [WideConditions](../integration/filter_test.go#L252) | | |
| Compose grouped predicates without a query per branch | native | | [ConditionGroups](../integration/query_dx_test.go#L150) | | |
| Transform nullable text without losing NULL | native | | [ColumnErgonomics](../integration/query_dx_test.go#L91) | | |
| Reuse a scoped query without changing its parent | native | [scope](../integration/cookbook_test.go#L50) | [ScopeIsolation](../integration/db_test.go#L347) | | |
| Combine AND and OR with ranges and patterns | native | [predicates](../integration/cookbook_test.go#L125) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [FilterSyntax](../benchmarks/columns_test.go#L52) |
| Negate a group without escaping its scope | native | | [WhereNot](../integration/filter_test.go#L139) | | |
| Exclude text patterns before loading a graph | native | [public](../integration/cookbook_test.go#L299) | [TypedGraphBudget](../benchmarks/columns_test.go#L103) | | [TypedGraph](../benchmarks/columns_test.go#L118) |
| Compare columns and normalize text | native | [expressions](../integration/cookbook_test.go#L158) | [MappedExpressions](../integration/expression_test.go#L12) | | |
| Bind values separately from mapped expressions | native | | [ScalarExpressions](../expression_test.go#L11) | | |
| Retain nullable scalar and binary arguments in typed conditions | native | | [TypedArgumentOwnership](../expression_test.go#L256) | | |
| Preserve typed inclusion and exclusion lists when callers reuse slices | native | | [TypedSetOwnership](../expression_test.go#L235) | | |
| Keep empty exclusion lists from authorizing writes | native | | [EmptyExclusion](../integration/filter_test.go#L16) | | |
| Reject bulk writes through negated empty membership queries | native | | [EmptyMembershipGuard](../integration/filter_test.go#L170) | | |
| Check child visibility even on statically empty membership queries | native | | [EmptyMembershipPolicy](../integration/filter_test.go#L220) | | |
| Filter by pairs of keys | native | | [KeyPairs](../integration/filter_test.go#L45) | | [NativeKeyLists](../integration/filter_test.go#L72) |
| Reject a foreign model or session in a subquery | native | | [TypedMembership](../expression_test.go#L164) | | |

## Retrieval

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Read a record by key | native | [key](../integration/cookbook_test.go#L60) | [ColumnReads](../benchmarks/shapes_test.go#L373) | [ColumnReads](../benchmarks/shapes_test.go#L373) | [Dispatch](../benchmarks/isolated/workload_test.go#L153) |
| Choose the first or last record by explicit ordering | native | [first](../integration/cookbook_test.go#L71) | [QuerySemantics](../benchmarks/shapes_test.go#L233) | [QuerySemantics](../benchmarks/shapes_test.go#L233) | |
| Fetch a sorted set of IDs | native | [ids](../integration/cookbook_test.go#L78) | [KeyListValidation](../binding_test.go#L66) | | [NativeKeyLists](../integration/filter_test.go#L72) |
| Test existence without returning a record | native | [exists](../integration/cookbook_test.go#L89) | | [WriteParity](../benchmarks/shapes_test.go#L470) | |
| Stream one row at a time | native | [each](../integration/cookbook_test.go#L223) | [EachBindingOwnership](../integration/read_test.go#L255) | | |
| Read bounded batches | native | [batches](../integration/cookbook_test.go#L233) | [NativeCursors](../integration/cursor_test.go#L18) | | [NativeBatches](../integration/cursor_test.go#L317) |
| Read one typed value | native | [value](../integration/cookbook_test.go#L403) | [ColumnReads](../benchmarks/shapes_test.go#L373) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Read a single column | native | [pluck](../integration/cookbook_test.go#L412) | [ColumnReads](../benchmarks/shapes_test.go#L373) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Remove duplicate values | native | [distinct](../integration/cookbook_test.go#L419) | [ColumnReads](../benchmarks/shapes_test.go#L373) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Order distinct nullable values before limiting the result | native | | [ExpressionReads](../integration/expression_test.go#L116) | | |

## Selection

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Project a subset into a report | native | [project](../integration/cookbook_test.go#L378) | [CookbookReads](../integration/cookbook_test.go#L15) | | [ProjectionScan](../benchmarks/report_test.go#L152) |
| Ignore presentation fields in typed reports and joins | native | | [ScanIgnoredFields](../integration/scan_test.go#L300) | | |
| Discard partial reports on conversion or callback failure | native | | [ScanAtomic](../integration/scan_test.go#L165) | | |
| Reject invalid aliases and mismatched report types | native | | [ScanErrors](../integration/scan_test.go#L120) | | |
| Alias a computed field and bind a fallback | native | | [ComputedFields](../integration/expression_test.go#L69) | | |
| Project a computed field under its original mapped name | native | [transformed](../integration/cookbook_test.go#L389) | [InferredReads](../integration/inferred_test.go#L148) | | [ComputedReport](../benchmarks/report_test.go#L241) |
| Reject duplicate or incompatible inferred output fields | native | | [ReadBindingErrors](../integration/inferred_test.go#L201) | | |
| Read a computed scalar directly or as a subquery | native | | [ExpressionReads](../integration/expression_test.go#L116) | | |
| Read the first typed report row and preserve a zero limit | native | | [ScanAtomic](../integration/scan_test.go#L165) | | |
| Use an explicit result instead of a dynamic exclusion list | partial | | [Reports](../integration/report_test.go#L15) | | |
| Use a scan callback for caller controlled cursor access | partial | | [EachBindingOwnership](../integration/read_test.go#L255) | | |

## Ordering

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Order by fallback values and break ties | native | [nullorder](../integration/cookbook_test.go#L171) | [ComputedFields](../integration/expression_test.go#L69) | | |
| Set null placement across dialects | native | | [ScalarExpressions](../expression_test.go#L11) | | |

## Pagination

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Page by offset with a total count | native | [page](../integration/cookbook_test.go#L196) | [Pages](../integration/read_test.go#L16) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Continue by the last visible key | native | [cursor](../integration/cookbook_test.go#L207) | [NativeCursors](../integration/cursor_test.go#L18) | | [NativeBatches](../integration/cursor_test.go#L317) |
| Preserve explicit null placement across cursor pages and batches | native | | [NativeCursors](../integration/cursor_test.go#L18) | | |
| Continue past null and empty binary keys without skipping rows | native | | [BinaryCursors](../integration/cursor_test.go#L107) | | |
| Continue with compound keys | native | | [CompoundCursor](../integration/cursor_test.go#L191) | | |
| Keep policy constraints outside cursor alternatives | native | | [ScopedPages](../integration/cursor_test.go#L356) | | |

## Aggregation

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Count rows without loading them | native | [count](../integration/cookbook_test.go#L98) | [QuerySemantics](../benchmarks/shapes_test.go#L233) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Read a nullable minimum or maximum | native | [scalar](../integration/cookbook_test.go#L427) | [ComputedFields](../integration/expression_test.go#L69) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Return a single pointer for nullable extrema on empty and mixed inputs | native | | [ExpressionReads](../integration/expression_test.go#L116) | | |
| Reject incompatible inferred aggregate destinations | native | | [ReportBinding](../integration/scan_test.go#L195) | | |
| Bind named nullable measures for empty and all-null groups | native | | [GroupedReport](../integration/group_test.go#L16) | | |
| Count distinct non-null owners | native | [nullagg](../integration/cookbook_test.go#L434) | [ColumnAggregates](../integration/column_aggregate_test.go#L11) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Count non-null values independently of row count | native | | [ColumnAggregates](../integration/column_aggregate_test.go#L11) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Sum a numeric column without a report struct | native | [numeric](../integration/cookbook_test.go#L748) | [ColumnAggregates](../integration/column_aggregate_test.go#L11) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Average a numeric column without truncating fractions | native | | [ColumnAggregates](../integration/column_aggregate_test.go#L11) | [ColumnReads](../benchmarks/shapes_test.go#L373) | |
| Rank groups and filter by count | native | [rank](../integration/cookbook_test.go#L487) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [GroupedReport](../benchmarks/report_test.go#L65) |
| Group by more than one field | native | [multiple](../integration/cookbook_test.go#L498) | [GroupedReport](../integration/group_test.go#L16) | | |
| Read distinct combinations without a count | native | [pairs](../integration/cookbook_test.go#L505) | [DistinctGroups](../integration/scan_test.go#L248) | | |
| Count duplicate keyless rows | native | [duplicates](../integration/cookbook_test.go#L972) | [AppendReports](../integration/append_test.go#L99) | | |
| Rank counts with a maximum using inferred fields | native | [summary](../integration/cookbook_test.go#L520) | [InferredReport](../integration/inferred_test.go#L13) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [ReportBinding](../benchmarks/report_test.go#L191) |
| Use a typed expression in scalar grouped and related aggregates | native | | [InferredExpressions](../integration/inferred_test.go#L261) | | |
| Reject missing and ambiguous inferred measures | native | | [InferredErrors](../integration/inferred_test.go#L102) | | |
| Filter and sort grouped measures by typed report fields | native | | [GroupedReport](../integration/group_test.go#L16) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [GroupedReport](../benchmarks/report_test.go#L65) |
| Compute a sum and a fractional average | native | [averages](../integration/cookbook_test.go#L755) | [GroupedReport](../integration/group_test.go#L16) | | |
| Infer the count field from a filtered path | native | | [ScanReport](../integration/scan_test.go#L52) | | |
| Return one named relationship aggregate without a sample | native | [countpath](../integration/cookbook_test.go#L441) | [InferredAlias](../integration/inferred_test.go#L341) | | [FailureReport](../benchmarks/report_test.go#L15) |
| Count two subsets of one path under separate aliases | native | [parent](../integration/cookbook_test.go#L456) | [CookbookReads](../integration/cookbook_test.go#L15) | | [FailureReport](../benchmarks/report_test.go#L15) |
| Test related existence without loading children | native | [presence](../integration/cookbook_test.go#L472) | [ScanReport](../integration/scan_test.go#L52) | | |
| Select a nullable maximum from a filtered path | native | [relatedagg](../integration/cookbook_test.go#L539) | [ScanReport](../integration/scan_test.go#L52) | | |
| Read two maxima from different columns on one relationship | native | | [InferredReads](../integration/inferred_test.go#L148) | | |
| Compute a nullable sum from a filtered path | native | | [ScanReport](../integration/scan_test.go#L52) | | |
| Compute a nullable average from a filtered path | native | | [ScanReport](../integration/scan_test.go#L52) | | |
| Select a nullable minimum from a filtered path | native | | [ScanReport](../integration/scan_test.go#L52) | | |
| Exclude hidden rows from grouped results | native | | [GroupedVisibility](../integration/group_test.go#L105) | | |

## Subqueries

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Select by a filtered column and keep eager loads | native | [membership](../integration/cookbook_test.go#L323) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [QueryShapes](../benchmarks/shapes_test.go#L15) | [TypedWorkloads](../benchmarks/shapes_test.go#L135) |
| Compare nullable and required subquery columns | native | | [InferredReads](../integration/inferred_test.go#L148) | | |
| Reuse a subquery on a relationship for loads and paged counts | native | | [InferredPathMembership](../integration/inferred_test.go#L392) | | |
| Reject relationship subqueries from a different session | native | | [PathMembershipScope](../integration/scope_input_test.go#L202) | | |
| Filter by the absence of a relationship | native | [missing](../integration/cookbook_test.go#L289) | [RelationshipFilters](../integration/relationship_filter_test.go#L12) | | |
| Filter by the number of related rows | native | [has](../integration/cookbook_test.go#L279) | [RelationshipFilters](../integration/relationship_filter_test.go#L12) | | |
| Require a matching grandchild | native | [hasnested](../integration/cookbook_test.go#L315) | [ChildPredicates](../integration/composition_test.go#L17) | | |
| Count groups from a derived table | sql | [derived](../integration/cookbook_test.go#L1022) | | | |
| Compose arbitrary correlated scalar subqueries | missing | | | | |

## Joins

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Return matching model pairs on typed keys | native | [joinmodels](../integration/cookbook_test.go#L332) | [InferredReads](../integration/inferred_test.go#L148) | [JoinVisibility](../benchmarks/shapes_test.go#L314) | |
| Pair matching reports on typed keys | native | [inner](../integration/cookbook_test.go#L344) | [JoinVisibility](../benchmarks/shapes_test.go#L314) | [JoinVisibility](../benchmarks/shapes_test.go#L314) | |
| Preserve unmatched and nullable right rows | native | [left](../integration/cookbook_test.go#L356) | [LeftJoinAs](../integration/left_join_test.go#L17) | [JoinVisibility](../benchmarks/shapes_test.go#L314) | |
| Scope both inputs and exclude deleted rows | native | | [LeftJoinScopes](../integration/left_join_test.go#L104) | | |
| Join a table twice with a non-equality condition | sql | [compound](../integration/cookbook_test.go#L1047) | | | |
| Count distinct pairs in a derived table | sql | [tuples](../integration/cookbook_test.go#L1035) | | | |
| Build a full outer join with typed projections | missing | | | | |

## Advanced SQL

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Generate model methods from SQL files | sql | | [ModelSQL](../integration/model_sql_test.go#L35) | | [ModelSQL](../integration/model_sql_test.go#L209) |
| Read the same model with All or First from a named SELECT | sql | | [ModelSQLRead](../integration/model_sql_test.go#L80) | | |
| Generate a SQL-only report without record methods | sql | | [DashboardSQL](../integration/model_sql_test.go#L265) | | |
| Scan embedded models and apply storage rules in named SQL | sql | | [NamedSQLApp](../cmd/ormgen/named_sql_app_test.go#L16) | | |
| Roll back named mutations on result conversion errors | sql | | [NamedMutations](../integration/model_sql_test.go#L310) | | |
| Map SQL column labels to a result struct | sql | | [RawAs](../integration/raw_as_test.go#L16) | | [RawAs](../benchmarks/raw_as_test.go#L12) |
| Rank rows in a common table expression | sql | [window](../integration/cookbook_test.go#L1002) | [WindowReport](../benchmarks/shapes_test.go#L94) | [WindowReport](../benchmarks/shapes_test.go#L94) | |
| Combine results with a union | sql | [union](../integration/cookbook_test.go#L1060) | | | |
| Build a recursive common table expression | missing | | | | |
| Keep free-form clause injection outside the typed builder | excluded | | | | |
| Execute bound application SQL in a shared transaction | sql | | [SharedTransaction](../integration/sqlc_test.go#L13) | | |

## Relationships

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Declare a one-to-one relationship and its inverse | native | [inverse](../integration/cookbook_test.go#L801) | [BelongsTo](../cmd/ormgen/catalog_app_test.go#L113) | | [References](../benchmarks/reference_test.go#L37) |
| Traverse a self-reference to a finite depth | native | | [Tree](../benchmarks/tree_test.go#L207) | | [Tree](../benchmarks/tree_test.go#L241) |
| Resolve polymorphic owners with discriminator checks | native | | [RelatedKeys](../integration/returning_test.go#L155) | | |
| Use separate inverses for two kinds of the same owner | native | | [MorphInverse](../cmd/ormgen/existing_test.go#L275) | | |
| Edit memberships on a keyless join table | native | | [KeylessPivot](../cmd/ormgen/existing_test.go#L222) | | |
| Reconcile InnoDB memberships from a borrowed transaction | native | | [MembershipSnapshot](../integration/contention_test.go#L376) | | |
| Attach independent owners to an empty InnoDB join table | native | | [MembershipOwners](../integration/contention_test.go#L411) | | |
| Refresh membership after a MySQL before hook reads another table | native | | [MembershipBeforeRead](../integration/contention_test.go#L475) | | |
| Recognize nullable GoForj integer and string references | native | | [GoForjNullableReferences](../cmd/ormgen/existing_test.go#L201) | | |
| Map a many-to-many pivot with attributes | native | | [LabelPaths](../cmd/ormgen/catalog_app_test.go#L60) | | [Memberships](../benchmarks/membership_test.go#L258) |

## Eager loading

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Merge repeated loads and reject competing scopes | native | | [RepeatedLoads](../integration/query_dx_test.go#L13) | | |
| Load nested and sibling relationships | native | [graph](../integration/cookbook_test.go#L244) | [GraphPages](../benchmarks/graph_test.go#L144) | | [Read](../benchmarks/isolated/reads_test.go#L234) |
| Limit filtered children per parent | native | [preload](../integration/cookbook_test.go#L267) | [ChildOrder](../integration/read_test.go#L216) | | [LimitedTags](../integration/catalog_test.go#L240) |
| Load relationships on existing owners | native | | [LoadMemberships](../benchmarks/membership_test.go#L288) | | [Memberships](../benchmarks/membership_test.go#L258) |
| Bound statements across owner batches | native | | [BatchedPaths](../integration/catalog_test.go#L178) | | [MembershipScopes](../benchmarks/membership_test.go#L450) |
| Reject replacement of a retained relationship pointer | native | | [ReplacedPath](../integration/scope_input_test.go#L293) | | |
| Keep reusable graph branches independent | native | | [PathBranches](../integration/scope_input_test.go#L153) | | |
| Combine visibility and paging with constrained eager loads | native | | [ScopedGraphMatrix](../integration/composition_test.go#L205) | | |

## Relationship writes

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Create a child through its parent | native | [child](../integration/cookbook_test.go#L584) | [RelatedCreate](../integration/returning_test.go#L93) | | |
| Create a single related profile | native | [profile](../integration/cookbook_test.go#L793) | [OwnerWritePolicy](../integration/returning_test.go#L223) | | |
| Attach pivot keys | native | [attach](../integration/cookbook_test.go#L772) | [Visibility](../integration/catalog_test.go#L76) | | |
| Replace the visible link set | native | [pivot](../integration/cookbook_test.go#L809) | [SingleOwnerTags](../integration/catalog_test.go#L320) | | |
| Detach and clear links | native | [detach](../integration/cookbook_test.go#L817) | [Visibility](../integration/catalog_test.go#L76) | | |
| Set a foreign key through an explicit model update | partial | | [UpdatesExplicitValues](../integration/updates_test.go#L15) | | |
| Require explicit graph writes to avoid implicit cascades | excluded | | | | |

## Inserts

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Insert rows and publish generated IDs | native | [many](../integration/cookbook_test.go#L573) | [WriteParity](../benchmarks/shapes_test.go#L470) | [WriteParity](../benchmarks/shapes_test.go#L470) | [Database](../benchmarks/crud_test.go#L61) |
| Skip ID readback for ingestion | native | [noids](../integration/cookbook_test.go#L592) | [AtomicIngestion](../benchmarks/ingestion_test.go#L204) | | [AtomicIngestion](../benchmarks/ingestion_test.go#L233) |
| Choose database defaults by typed selector | native | [defaults](../integration/cookbook_test.go#L720) | [TypedWriteOptions](../integration/updates_test.go#L234) | | |
| Read back trigger effects inside the writer transaction | native | | [StoredKeys](../integration/returning_test.go#L196) | | |
| Roll back a later chunk without publishing earlier IDs | native | | [BatchGeneratedIDs](../integration/batch_table_test.go#L47) | | |
| Abort a batch on a failing trigger | native | | [SQLiteBatchTrigger](../integration/sqlite_keys_test.go#L54) | | |

## Updates

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Apply fractional increments to floating point columns | native | | [ColumnErgonomics](../integration/query_dx_test.go#L91) | | |
| Identify invalid query scopes without exposing values | native | | [ScopeDiagnostics](../integration/query_dx_test.go#L248) | | |
| Write only selected fields including zero and NULL | native | [selected](../integration/cookbook_test.go#L602) | [UpdatesExplicitValues](../integration/updates_test.go#L15) | [QuerySemantics](../benchmarks/shapes_test.go#L233) | [SelectedUpdate](../benchmarks/shapes_test.go#L194) |
| Change one row by identity | native | [one](../integration/cookbook_test.go#L616) | [WriteParity](../benchmarks/shapes_test.go#L470) | [WriteParity](../benchmarks/shapes_test.go#L470) | |
| Set a nullable field to SQL NULL or a scalar value | native | [unassign](../integration/cookbook_test.go#L627) | [UpdatesExplicitValues](../integration/updates_test.go#L15) | | |
| Apply different changes to a batch | native | [eachupdate](../integration/cookbook_test.go#L638) | [ReusableChanges](../integration/updates_test.go#L202) | | [UpdateEach](../benchmarks/update_each_test.go#L17) |
| Preserve SQL NULL for absent pointers with custom encoders | native | | [NullableModelWrites](../integration/null_write_test.go#L35) | | |
| Retain the original owner in nullable filters and assignments | native | | [ReusableNullableValues](../integration/updates_test.go#L269) | | |
| Combine a replacement with an atomic increment | native | [increment](../integration/cookbook_test.go#L729) | [UpdatesExplicitValues](../integration/updates_test.go#L15) | | [TypedWorkloads](../benchmarks/shapes_test.go#L135) |
| Save a complete record without an implicit insert | native | [save](../integration/cookbook_test.go#L648) | [TypedHooks](../integration/edit_test.go#L238) | | |
| Check a typed revision column for stale edits | native | [cas](../integration/cookbook_test.go#L737) | [TypedWriteOptions](../integration/updates_test.go#L234) | | |
| Roll back changes when a hook vetoes the operation | native | | [UpdatesHookRollback](../integration/updates_test.go#L168) | | |

## Conflicts

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Find a visible winner or insert defaults | native | [findcreate](../integration/cookbook_test.go#L659) | [FindOrCreate](../integration/find_or_create_test.go#L14) | | |
| Initialize an absent record in Go and explicitly choose when to write | partial | | [FindOrCreate](../integration/find_or_create_test.go#L14) | | |
| Keep the first row for a unique key | native | [ignore](../integration/cookbook_test.go#L667) | [ConflictBatches](../integration/conflict_batch_test.go#L16) | | |
| Replace selected fields in a batch | native | [upsert](../integration/cookbook_test.go#L678) | [ConflictBatches](../integration/conflict_batch_test.go#L16) | | [Upsert](../integration/upsert_bench_test.go#L12) |
| Read the stored row after either branch | native | [readback](../integration/cookbook_test.go#L688) | [UpsertReturning](../integration/upsert_returning_test.go#L14) | | |
| Reject competing unique indexes atomically | native | | [CompetingIndexes](../integration/edit_test.go#L100) | | |
| Keep hidden winners out of insert and readback results | native | | [UpsertReturningVisibility](../integration/upsert_returning_test.go#L94) | | |
| Protect duplicate inserts from hidden rows | native | | [IgnoreVisibility](../integration/conflict_batch_test.go#L119) | | |
| Check competing writers on the same key | native | | [CompetingWriters](../integration/contention_test.go#L22) | | |
| Preserve trigger behavior on MySQL | native | | [MySQLConflictTriggers](../integration/contention_test.go#L280) | | |

## Deletion

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Delete a filtered record without soft deletion | native | [harddelete](../integration/cookbook_test.go#L702) | [WriteParity](../benchmarks/shapes_test.go#L470) | [WriteParity](../benchmarks/shapes_test.go#L470) | |
| Soft delete a visible row | native | [delete](../integration/cookbook_test.go#L827) | [DeletedReads](../integration/composition_test.go#L117) | | |
| Read deleted rows under the tenant policy | native | [trash](../integration/cookbook_test.go#L837) | [DeletedReads](../integration/composition_test.go#L117) | | |
| Restore selected rows | native | [restore](../integration/cookbook_test.go#L844) | [DeletedReads](../integration/composition_test.go#L117) | | |
| Keep blanket policy bypass out of unscoped reads | excluded | | | | |

## Transactions

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Roll back a nested callback with a savepoint | native | [savepoint](../integration/cookbook_test.go#L873) | [NativeContracts](../integration/db_test.go#L166) | | |
| Bind a caller-owned transaction | native | [bind](../integration/cookbook_test.go#L896) | [SharedTransaction](../integration/sqlc_test.go#L13) | | |
| Reuse prepared statements across requests | native | [statement_cache](../integration/cookbook_test.go#L851) | [StatementCacheLifetime](../integration/session_test.go#L339) | | [ConcurrentLookup](../benchmarks/native_test.go#L121) |
| Keep a prepared session inside its lifetime | native | [prepared](../integration/cookbook_test.go#L861) | [PreparedLifetime](../integration/session_test.go#L17) | | |
| Cancel a wait for a prepared statement | native | | [PrepareFailure](../integration/session_test.go#L289) | | |
| Use database/sql to pin an individual connection outside a transaction | partial | | [PoolPrepared](../integration/session_test.go#L178) | | |

## Concurrency

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Lock a queue page and skip locked rows | native | [lock](../integration/cookbook_test.go#L922) | [LockOwnership](../integration/session_test.go#L150) | | |
| Keep a lock until its caller transaction ends | native | | [LockOwnership](../integration/session_test.go#L150) | | |
| Partition work across a shared pool | native | | [MonitorTraffic](../benchmarks/traffic_test.go#L225) | | [MonitorTraffic](../benchmarks/traffic_test.go#L238) |

## Lifecycle

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Run typed callbacks in order and roll back vetoes | native | | [TypedHooks](../integration/edit_test.go#L238) | | |
| Prevent readback callbacks from publishing rejected rows | native | | [ReturningHooks](../integration/returning_test.go#L248) | | |
| Round-trip a custom stored representation through generated bindings | native | | [StringKeys](../cmd/ormgen/string_keys_test.go#L19) | | |
| Bind policy-sensitive values once | native | | [CheckedBinding](../integration/edit_test.go#L354) | | |
| Leave key management and compression formats to application codecs | excluded | | | | |

## Security

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Reject unsafe writes and incomplete conditions | native | | [ReadGuards](../integration/composition_test.go#L87) | | |
| Protect tenant boundaries during bulk updates | native | | [UpdatesVisibility](../integration/updates_test.go#L123) | | |
| Reject malformed relationship filters before writes | native | | [InvalidRelationshipFilters](../integration/relationship_filter_test.go#L67) | | |
| Reject missing and mutable binary scope inputs | native | | [BinaryScope](../integration/scope_input_test.go#L20) | | |
| Reject a disallowed route without fallback | native | | [RejectedRoute](../integration/db_test.go#L428) | | |

## Infrastructure

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Route reads to replicas and pin writer reads | native | [route](../integration/cookbook_test.go#L991) | [Routes](../integration/db_test.go#L61) | | |
| Pin a graph to one resolved reader | native | | [RoutedComposition](../integration/composition_test.go#L149) | | |
| Resolve a shard and physical table | native | | [LeftJoinScopes](../integration/left_join_test.go#L104) | | |
| Handle stale and unavailable PostgreSQL replicas | native | | [ReplicaEndpoints](../integration/session_test.go#L99) | | |
| Resolve writes once per batch | native | | [WriteRouting](../integration/edit_test.go#L404) | | |

## Observability

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Inspect reports and grouped counts before execution | native | [inspectgroups](../integration/cookbook_test.go#L188) | [ReportInspect](../integration/query_dx_test.go#L196) | | |
| Inspect a query without execution | native | [inspect](../integration/cookbook_test.go#L179) | [TypedFilter](../benchmarks/columns_test.go#L30) | | [FilterSyntax](../benchmarks/columns_test.go#L52) |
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
| Generate selectors on new native models and protect dynamic table bindings | native | | [ScaffoldDiscovery](../cmd/ormgen/existing_test.go#L442) | | |
| Detect declarations without overwriting user code | native | | [NativeDiscovery](../cmd/ormgen/native_test.go#L16) | | |
| Preview changes and fail on drift | native | | [SyncCheck](../cmd/ormgen/drift_test.go#L18) | | |
| Retire obsolete generated methods on migration | native | | [RemoveInlineQueries](../cmd/ormgen/inline_test.go#L9) | | |
| Generate typed selectors only for opted-in models | native | | [ColumnOptIn](../cmd/ormgen/existing_test.go#L387) | | |
| Keep named string and nullable selector types | native | | [ColumnBinding](../cmd/ormgen/native_test.go#L252) | | |
| Inspect nullable database metadata and text families | native | | [MySQLSchema](../cmd/ormgen/mysql_test.go#L17) | | |
| Preserve edits while removing obsolete reverse fields | native | | [OwnerMigration](../cmd/ormgen/catalog_app_test.go#L166) | | |

## Performance

| Behavior | Support | Example | Test | GORM comparison | Benchmark |
| --- | --- | --- | --- | --- | --- |
| Bound allocations for ordinary typed filters | native | | [TypedFilter](../benchmarks/columns_test.go#L30) | | [FilterSyntax](../benchmarks/columns_test.go#L52) |
| Bound statement counts for nested loads | native | | [Reads](../benchmarks/isolated/reads_test.go#L259) | | [Read](../benchmarks/isolated/reads_test.go#L234) |
| Bound construction costs for nested preloads | native | | [RelationshipAllocations](../benchmarks/columns_test.go#L129) | | [Build](../benchmarks/isolated/workload_test.go#L83) |
| Check results and statement budgets for mixed workflows | native | | [Workload](../benchmarks/workload_test.go#L243) | | [Workload](../benchmarks/workload_test.go#L291) |
| Compare dispatch through a deterministic driver | native | | [Dispatch](../benchmarks/isolated/workload_test.go#L203) | | [Dispatch](../benchmarks/isolated/workload_test.go#L153) |
| Measure parallel reads and garbage collection | native | | [MonitorTraffic](../benchmarks/traffic_test.go#L225) | | [Parallel](../benchmarks/isolated/workload_test.go#L161) |
