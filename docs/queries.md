# Query Cookbook

[Lookups](#find-one-or-many) · [Filters](#combine-predicates) · [Pagination](#page-and-stream) · [Relationships](#load-relationships) · [Joins](#subqueries-and-joins) · [Reports](#aggregate-and-rank)

Run the [examples](../integration/cookbook_test.go) on in-memory SQLite from the repository root. The tests include the setup, error handling, and expected rows.

```bash
go -C integration test -run Cookbook -count=1 .
```

<a id="start-with-the-model"></a>

## Start with the Database Session

Use the [session](../README.md#installation) and [dashboard models](../dashboard) with your request context. The tests use two enabled monitors. Checkout has three checks and Search has one. Worker is disabled and has no checks.

```go
m := dashboard.Monitors()
c := dashboard.Checks()

monitors := db.Query[dashboard.Monitor]()
checks := db.Query[dashboard.Check]()
active := monitors.Filter(m.Enabled.Eq(true))
failed := checks.Filter(c.Status.Eq("down"))
```

Use `m` for monitor columns and `c` for check columns. Go [rejects columns from another model](../testdata/nativeapp/invalid.go.txt) at compile time. Check `err` before using each result.

If your package already defines `Monitors`, sync reports the conflict. Use `dashboard.Monitor{}.Columns()` in that case. Existing `dashboard.Monitor{}.Query(db)` calls still work.

Filtering `monitors` leaves the original query unchanged. To reuse a filter across several queries, give it a name.

```go
outages := func(q dashboard.MonitorQuery) dashboard.MonitorQuery {
	return q.Filter(dashboard.Monitors().LastStatus.Eq("down"))
}
offline, err := outages(active).All(ctx)
```

## Find One or Many

Look up a primary key within a filter. A missing or hidden row returns `sql.ErrNoRows`.

```go
checkout, err := active.ByID(ctx, 1)
```

Choose the first or last row with an explicit order. Without an order, the database can return any match.

```go
latest, err := failed.Sort(c.ID.Desc()).First(ctx)
```

Fetch a set of keys in a predictable order. An empty ID slice matches nothing.

```go
ids := []int64{1, 2}
rows, err := monitors.
	WhereIDs(ids).
	Sort(m.Name.Asc()).
	All(ctx)
```

Check whether any row matches without loading the model.

```go
found, err := failed.
	Filter(c.MonitorID.Eq(checkout.ID)).
	Exists(ctx)
```

Count all matching rows before adding an order, limit, offset, or preload.

```go
total, err := failed.Count(ctx)
```

## Filter a Boolean Column

Use `Eq` for Boolean values, just as you would for a name or ID. If a request supplies a `bool` named `wantEnabled`, pass it directly to the filter.

```go
matching := monitors.Filter(m.Enabled.Eq(wantEnabled))
```

With `true`, the query selects Checkout and Search. With `false`, it selects Worker. Neither value matches NULL. Use `IsNull()` to find missing values on a nullable column.

If you count rows by a Boolean column on PostgreSQL, the [optional pgx integration](../SESSIONS.md#count-boolean-values-with-pgx) can reuse a plan for each value. The filter stays the same.

## Combine Predicates

Use `And` and `Or` to group conditions. Here the enabled and status filters apply to both alternatives. Keep `WhereAny` for branches built from separate queries.

```go
checkoutName := m.ID.Between(1, 2).
	And(m.Name.Like("Che%"))
matches, err := active.
	Filter(
		checkoutName.Or(m.OwnerID.IsNull()),
		m.LastStatus.NotIn("idle", "paused"),
	).
	All(ctx)
```

Match each monitor with a specific status. Two independent `In` filters would also return the other combinations. The ORM compiles matching groups of equality checks into a single row comparison with `IN`.

```go
primary := c.MonitorID.Eq(1).And(c.Status.Eq("down"))
secondary := c.MonitorID.Eq(2).And(c.Status.Eq("up"))
selectedChecks, err := checks.
	Filter(primary.Or(secondary)).
	Sort(c.ID.Asc()).
	All(ctx)
```

Compare a nullable ID with ordinary numbers. Use `IsNull()` for monitors without an owner and `IsNotNull()` for monitors with one.

```go
assigned, err := active.Filter(m.OwnerID.In(9, 12)).All(ctx)
```

Nullable strings support `Like`, `NotLike`, `Matches`, `Trim`, `Upper`, and `Lower`. The result of a text transformation stays nullable.

Compare two columns, normalize a name, and set the placement of nulls.

```go
named, err := monitors.
	Filter(
		m.ID.Compare(orm.LT, m.OwnerID),
		m.Name.Trim().Lower().Eq("checkout"),
	).
	Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc()).
	All(ctx)
```

Use `Eq`, `Ne`, `Gt`, `Gte`, `Lt`, `Lte`, `Between`, `In`, `NotIn`, `IsNull`, and `IsNotNull` on mapped columns. An empty `NotIn` adds no restriction. It cannot authorize a write on its own.

Order by the owner ID when present and fall back to the monitor ID when it is NULL.

```go
effective := m.OwnerID.Coalesce(m.ID)
sorted, err := active.Sort(effective.Asc(), m.ID.Asc()).All(ctx)
```

Inspect a parameterized statement before execution. The second result counts arguments and keeps values private.

```go
statement, arguments, err := active.
	Filter(m.ID.NotIn(2, 3)).
	Inspect(ctx)
```

Call `Inspect` on a report or a grouped count to review its projection, filters, and grouping without fetching rows.

```go
groups := failed.GroupBy(c.MonitorID).HavingAtLeast(2).OrderByCountDesc()
statement, arguments, err = groups.Inspect(ctx)
```

## Page and Stream

Return one page and the matching total. The count and page are separate reads. Use a transaction with the isolation your snapshot needs.

```go
page, count, err := active.
	Sort(m.ID.Asc()).
	Offset(1).
	Limit(1).
	AllWithCount(ctx)
```

Set a positive `Limit` before `PageAfter`. For a continuation, keep the same filters and order. Pass the last row back only when another page exists.

```go
owners := m.OwnerID.Asc().NullsLast()
q := active.
	Sort(owners, m.ID.Desc()).
	Limit(1)
part, more, err := q.PageAfter(ctx, nil)
if err == nil && more {
	last := &part[len(part)-1]
	part, more, err = q.PageAfter(ctx, last)
}
```

Use `AllAfter(ctx, last)` when you only need the next rows. Cursors use mapped ordering columns. See [compound and nullable cursors](../integration/cursor_test.go).

Stream one model at a time. Return an error from the callback to stop. This example appends to a `[]string` named `names`.

```go
err = active.Sort(m.ID.Asc()).Each(ctx, func(row dashboard.Monitor) error {
	names = append(names, row.Name)
	return nil
})
```

`Each` keeps the connection open during the callback. If your pool has one connection, another query in the callback can block waiting for it. Use `Batches` to close each page before the callback runs.

```go
processed := 0
err = monitors.Batches(ctx, 2, func(batch []dashboard.Monitor) error {
	processed += len(batch)
	return nil
})
```

## Load Relationships

Start with the model you want back. In the [blog example](../benchmarks/models/blog/models.go), a blog has many posts and each post has many comments.

For a public feed, start with published posts. The ORM loads the page in one query and the comments for all 20 posts in a second query.

```go
posts, err := db.Query[blog.Post]().
	Filter(blog.Posts().Published.Eq(true)).
	Sort(blog.Posts().ID.Desc()).
	Limit(20).
	WithComments().
	All(ctx)
```

For an editor's archive, start with one blog. This loads all its posts, including drafts, and attaches the comments to each post.

```go
archive, err := db.Query[blog.Blog]().
	WithPosts(blog.Post{}.WithComments()).
	ByID(ctx, blogID)
```

Read the discussion for a post from `archive.Posts[i].Comments`. The [relationship benchmarks](../benchmarks/models/README.md#load-posts-and-comments) measure both query shapes on PostgreSQL and SQLite.

### Filter Posts and Comments

Load the newest comment **per post**. The limit on the relationship applies separately to each post. Published posts with no comments stay in the feed.

```go
published := db.Query[blog.Post]().Filter(blog.Posts().Published.Eq(true))
comments := blog.Post{}.WithComments()
withLatest, err := published.
	With(comments.Sort(blog.Comments().ID.Desc()).Limit(1)).
	Sort(blog.Posts().ID.Desc()).
	Limit(20).
	All(ctx)
```

Find posts with at least two comments and load the discussion. Drop `WithComments()` if you only need the posts.

```go
discussed, err := published.
	WhereHasAtLeast(comments, 2).
	WithComments().
	All(ctx)
```

Find posts still waiting for their first comment.

```go
unanswered, err := published.WhereMissing(comments).All(ctx)
```

To return the full discussion when one comment matches a search, filter the posts with `WhereHas` and load the unfiltered comments.

```go
matching := comments.Filter(blog.Comments().Body.Like("%Thanks%"))
threads, err := published.
	WhereHas(matching).
	WithComments().
	All(ctx)
```

Find blogs with at least one published post that has comments. This query returns blogs alone.

```go
activePosts := blog.Blog{}.WithPosts().
	Filter(blog.Posts().Published.Eq(true)).
	WhereHas(comments)
blogs, err := db.Query[blog.Blog]().WhereHas(activePosts).All(ctx)
```

### Combine Sibling and Nested Loads

In the dashboard example, notes on a monitor and notes on a check share a table and use different owner kinds.

```go
checkNotes := dashboard.Check{}.WithNotes()
graph, err := monitors.
	WithNotes().
	WithChecks(checkNotes).
	ByID(ctx, checkout.ID)
```

Repeated loads of the same path share a query and retain nested children. If filters, order, or limits conflict, build one path with the intended scope.

<details>
<summary>Apply the same filters to the monitoring dashboard</summary>

Load the newest matching child **per parent**. The order and limit belong to the relationship. A parent with no match stays in the result.

```go
down := dashboard.Monitor{}.WithChecks().
	Filter(c.Status.Eq("down"))
withLatest, err := active.
	With(down.Sort(c.ID.Desc()).Limit(1)).
	Sort(m.ID.Asc()).
	All(ctx)
```

Filter parents by the number of matching children. Load the same path explicitly when the response also needs those children.

```go
unhealthy, err := active.
	WhereHasAtLeast(down, 2).
	With(down).
	All(ctx)
```

Find monitors without any checks. A filtered path would test only the matching children.

```go
history := dashboard.Monitor{}.WithChecks()
untested, err := monitors.
	WhereMissing(history).
	All(ctx)
```

To show all checks for public monitors with a failure, reuse `active` and the `down` path. The relationship supplies the join keys. Only the parent filter uses `down`.

```go
public := active.Filter(m.Name.NotLike("internal-%"))
incidents, err := public.WhereHas(down).
	Sort(m.ID.Desc()).Limit(32).
	WithChecks().All(ctx)
```

Require a matching grandchild without loading the graph.

```go
annotated := down.WhereHas(dashboard.Check{}.WithNotes())
flagged, err := monitors.WhereHas(annotated).All(ctx)
```

</details>

## Load Nested Relationships

In the [quick start](../README.md#run-the-example), Checkout and its check both have ID 1. Reuse the `active` query from that example. Their notes share a table, so the [relationship declarations](models.md#declare-relationships) also match the owner kind. The outer `WithNotes()` loads "Production" for Checkout. The nested one loads "HTTP 200" for its check.

```go
page, err := active.
	WithChecks(dashboard.Check{}.WithNotes()).
	WithNotes().
	All(ctx)
if err != nil {
	return err
}

for _, monitor := range page {
	for _, note := range monitor.Notes {
		fmt.Println("Monitor note:", note.Body)
		// Monitor note: Production
	}
	for _, check := range monitor.Checks {
		for _, note := range check.Notes {
			fmt.Println("Check note:", note.Body)
			// Check note: HTTP 200
		}
	}
}
```

This example runs four queries, one each for monitors, checks, check notes, and monitor notes. The ORM skips empty branches and splits large sets of IDs into batches. See [loading and filtering relationships](../GUIDE.md#read-a-graph) for batch limits, counts, and pagination.

## Subqueries and Joins

Prefer `WhereHas` for a declared relationship. For independent queries on the same session, use a single-column membership subquery. The inner and outer columns must have compatible Go types.

```go
affected, err := active.
	Filter(m.ID.InQuery(failed, c.MonitorID)).
	All(ctx)
```

Use `Join` for complete models. Each failing check produces a pair with a monitor in `Left` and a check in `Right`. A monitor with two failures appears twice. Use `WithChecks` to get one monitor with a slice of checks.

```go
joined, err := active.Join(ctx, m.ID, failed, c.MonitorID)
```

When you only need the monitor name and check status, use `InnerJoinAs` to select those fields. The join keys can stay out of both results.

```go
type App struct{ Name string }
type Check struct{ Status string }

pairs, err := active.InnerJoinAs[App, Check](
	ctx, m.ID, failed, c.MonitorID,
)
```

Both join keys must belong to their source models and share an underlying value type. A null key never matches another row.

Keep unmatched parents with a left join. A nil child ID distinguishes an absent row from a nullable value on an existing row.

```go
type OptionalCheck struct {
	ID     *int64
	Status *string
}
allPairs, err := active.LeftJoinAs[App, OptionalCheck](
	ctx, m.ID, failed, c.MonitorID,
)
```

## Select Fields and Values

Choose the result type with `Report[Card]()`. The database reads the columns that match the exported fields. Mark application-only fields with `db:"-"` to skip them. This query returns a `[]Card` containing just the IDs and names.

```go
type Card struct {
	ID   int64
	Name string
}
cards, err := active.Sort(m.ID.Asc()).Report[Card]().All(ctx)
```

For one card, call `active.Report[Card]().First(ctx)`. An empty result returns `sql.ErrNoRows` from `First` and an empty slice from `All`. A scan or callback error discards partial results. Use `active.All(ctx)` for full models and eager loads.

Uppercase each name and substitute zero for a missing owner. Each expression keeps its source field name.

```go
type Label struct {
	Name    string
	OwnerID int64
}
labels, err := active.Sort(m.ID.Asc()).Report[Label]().
	Field(m.Name.Upper()).
	OrDefault(m.OwnerID, 0).
	All(ctx)
```

The result contains `CHECKOUT` with owner 9 and `SEARCH` with owner 0. The stored values stay unchanged. To rename a field, pass its address as shown in the [projection guide](../GUIDE.md#filter-and-sort-with-go-fields).

Read a single value from one matching row.

```go
name, err := m.Name.
	From(monitors.WhereID(1)).
	First(ctx)
```

Read one column from many rows. The column supplies the Go result type.

```go
statuses, err := c.Status.From(checks.Sort(c.ID.Asc())).All(ctx)
```

Get the distinct statuses for this set of checks.

```go
unique, err := c.Status.From(checks).
	Distinct(ctx)
```

## Aggregate and Rank

For a single aggregate, choose the column and pass the filtered query to `From`. Use `Min` or `Max` for the lowest or highest value. A nil result means no non-null values contributed.

```go
lastID, err := c.ID.From(failed).Max(ctx)
```

Count distinct owners without transferring their IDs. `active.Count(ctx)` counts monitors, `dashboard.Monitors().OwnerID.From(active).Count(ctx)` counts assigned monitors, and `CountDistinct` counts different owners. Both column counts skip NULL.

```go
distinct, err := m.OwnerID.From(active).CountDistinct(ctx)
```

Use `Sum` or `Avg` on a numeric column. For example, `dashboard.Checks().ID.From(failed).Avg(ctx)` returns a `*float64`. For several aggregates in one statement, use a [grouped report](writes.md#defaults-and-concurrent-edits).

Reuse `down` from the [dashboard filters](#combine-sibling-and-nested-loads) to count failed checks without loading any checks. The database selects `Name` and counts matching checks in one statement. `Failures` is the only field outside the monitor model and has the exact count type, `int64`. Search stays in the result with a count of zero.

```go
type Overview struct {
	Name     string
	Failures int64
}
overview, err := active.
	Sort(m.ID.Asc()).
	Report[Overview]().
	WithCount(down).
	All(ctx)
```

The ORM looks for `ChecksCount` first. If the report has two custom fields like `Failures` and `Successes`, bind each count to its destination. The addresses identify the fields. `All` returns a `[]Health` and leaves `h` untouched.

```go
type Health struct {
	Name                string
	Failures, Successes int64
}
up := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("up"))
var h Health
health, err := active.Sort(m.ID.Asc()).Report(&h).
	WithCount(down, &h.Failures).
	WithCount(up, &h.Successes).
	All(ctx)
```

On MySQL, use a regular child table for two counts on the same path. MySQL rejects repeated references to a temporary table in one statement.

If the page only needs a yes or no answer, use an existence check instead of counting every failure.

```go
type Alert struct {
	Name         string
	ChecksExists bool
}
alerts, err := active.
	Sort(m.ID.Asc()).
	Report[Alert]().
	WithExists(down).
	All(ctx)
```

Rank all matching groups before limiting the result. This returns one row per monitor with at least two failures.

```go
ranked, err := failed.GroupBy(c.MonitorID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	Count(ctx)
```

Read `row.Key.MonitorID` and `row.Count`. Ties sort by the grouping keys. Each key occupies the size of the model in Go, with unselected fields set to zero. A narrow projection can save memory for wide models.

Group by several columns. Here the database returns three combinations across the two monitored services.

```go
totals, err := checks.GroupBy(c.MonitorID, c.Status).Count(ctx)
```

To get just the distinct pairs, use a report with one field per grouping key. Two failed checks on the same monitor produce a single row for that status.

```go
type MonitorStatus struct {
	MonitorID int64
	Status    string
}
distinctPairs, err := checks.
	Report[MonitorStatus]().
	GroupBy(c.MonitorID, c.Status).
	All(ctx)
```

Add the highest failing check ID to each count. The result type names the grouping key and the two measures.

```go
type FailureSummary struct {
	MonitorID int64
	Count     int64
	MaxID     int64
}
summaries, err := failed.Report[FailureSummary]().
	GroupBy(c.MonitorID).
	Count().
	Max(c.ID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	All(ctx)
```

`Count()` fills `Count`. For other measures, combine the operation and the mapped column name. For example, `Max(dashboard.Checks().ID)` fills `MaxID`. The ORM checks names and measure types before running the query. A missing or ambiguous field returns an error. Ties sort by the grouping keys in report order.

For [custom field names](../GUIDE.md#combine-several-measures), bind aliases explicitly. The [report tests](../integration/inferred_test.go) exercise both forms against the same data.

Get the largest matching check ID for each monitor. The relationship, operation and column give the result its name, `ChecksMaxID`. A monitor without failures has a nil `ChecksMaxID`. The same pattern works for `WithMin`, `WithSum` and `WithAvg`. Use a pointer to the child field type for sums and extrema, and `*float64` for averages. Sums and averages accept only numeric columns.

```go
type Latest struct {
	ID          int64
	ChecksMaxID *int64
}
lastFailures, err := active.
	Sort(m.ID.Asc()).
	Report[Latest]().
	WithMax(down, c.ID).
	All(ctx)
```

The generated path supplies the field name. If your bindings predate this feature, run `ormgen sync -native` with the matching generator, or use an explicit alias such as `Report(&h).WithCount(down, &h.Failures)`. The compiler checks that the child selector belongs to the path's child type. The query checks the mapping and inferred output field before reading rows.
