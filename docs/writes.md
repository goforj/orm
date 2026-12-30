# Write Records

[Choose a method](#choose-a-write-method) · [Inserts](#insert-rows-and-children) · [Updates](#update-selected-fields) · [Conflicts](#handle-conflicts) · [Deletes](#delete-and-restore) · [Locks](#transactions-and-locks)

The [SQLite example](../integration/examples/quickstart/main.go) records a check and updates the monitor in one transaction. The [write tests](../integration/cookbook_test.go) cover bulk changes, conflicts, and concurrent edits. Each example uses an [open session](../README.md#installation) and a context.

## Write in a Transaction

The [quick start](../README.md#quick-start) creates Checkout before it reads the page. Pass a pointer to `Insert` so it can set `monitor.ID`.

```go
monitor := dashboard.Monitor{Name: "Checkout", Enabled: true}
if err := db.Query[dashboard.Monitor]().Insert(ctx, &monitor); err != nil {
	return err
}
```

When a check finishes, save the history row and update the monitor's status together. The [dashboard package](../dashboard/check.go) uses the same `tx` for both writes.

```go
func RecordCheck(ctx context.Context, db orm.DB, monitorID int64, status string) error {
	return db.Transaction(ctx, func(tx orm.DB) error {
		check := Check{MonitorID: monitorID, Status: status}
		if err := tx.Query[Check]().Insert(ctx, &check); err != nil {
			return err
		}
		return tx.Query[Monitor]().UpdateOne(ctx, monitorID, Monitors().LastStatus.Set(status))
	})
}
```

If the monitor is missing, `UpdateOne` returns `sql.ErrNoRows` and the transaction rolls back the check. `LastStatus.Set(status)` writes only the status, even when the value is an empty string.

For multiple rows, see [bulk inserts, upserts, and updates](../GUIDE.md#write-records).

### Choose a Write Method

If a request changes one field, write that field explicitly. Saving a partially populated struct can replace other columns with Go zero values.

| Intent | Method | Behavior |
| --- | --- | --- |
| Create a row | [`Insert`](#insert-rows-and-children) | Pass a pointer to receive the generated ID. Use `InsertReturning` to read back stored defaults. |
| Save a complete model | [`Save`](#update-selected-fields) | An unset generated key inserts. An existing key must match a visible row. A missing row does not trigger a fallback insert. |
| Change one row by key | [`UpdateOne`](#update-selected-fields) | Write only the assignments you supply. Use `SetNull()` to clear a nullable value. |
| Change several rows | [`Filter(...).Update`](#update-selected-fields) | Apply one change to every match. Use `UpdateEach` for different changes per key. |
| Create or update by a unique key | [`OnConflict`](#handle-conflicts) | Choose whether to keep the existing row, ignore a duplicate, or replace selected fields. |
| Remove a row | [`DeleteRecord` or `Delete`](#delete-and-restore) | Use `DeleteRecord` for record callbacks. Use a filtered `Delete` for a set of rows. |

### When Hooks Run

Use [model callbacks](../SESSIONS.md#choose-callback-scope) when a rule needs the whole record. For example, `BeforeSave` can inspect a second field before a create or save. An `AfterSave` error can still roll back the write.

`UpdateOne` and filtered `Update` skip record callbacks. [Field storage rules](models.md#field-storage) still apply to typed assignments. A field that always needs encryption belongs in `Fields`. If encryption depends on a second field, use a complete record and a hook for every write to that value.

## Insert Rows and Children

The batch examples start with empty [dashboard tables](../dashboard/schema.sql) and a unique index on monitor names. Use the [query bindings](queries.md#start-with-the-database-session) `monitors := db.Query[dashboard.Monitor]()` and `checks := db.Query[dashboard.Check]()`.

Keep generated IDs when later writes need them. Here `owner` is an `int64`.

```go
batch := []dashboard.Monitor{
	{Name: "Checkout", Enabled: true, OwnerID: &owner},
	{Name: "Search", Enabled: true, OwnerID: &owner},
}
err := monitors.InsertMany(ctx, batch)
```

Insert a check through a visible owner. The relationship supplies the foreign key.

```go
check, err := monitors.InsertRelated(ctx, batch[0].ID,
	dashboard.Monitor{}.WithChecks(), dashboard.Check{Status: "down"})
```

Skip ID readback for an import that only needs success or failure.

```go
err = checks.InsertManyWithoutIDs(ctx, []dashboard.Check{
	{MonitorID: batch[0].ID, Status: "up"},
	{MonitorID: batch[1].ID, Status: "up"},
})
```

The ORM splits large writes at driver parameter limits. Hooks can require extra statements. On MySQL and MariaDB, `InsertMany` writes one row at a time when it cannot verify which generated ID belongs to each row. See [when the writer can batch inserts](../GUIDE.md#mysql-batches-with-generated-ids) and the [batch tests](../integration/conflict_batch_test.go).

## Update Selected Fields

Disable two monitors and clear their owners in one statement. An omitted selected field writes its Go zero value. Leave a field out of `Select` to keep its stored value.

```go
ids := []int64{batch[0].ID, batch[1].ID}
changed, err := monitors.WhereIDs(ids).
	Select(dashboard.Monitors().Enabled, dashboard.Monitors().OwnerID).
	Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil})
```

Assign an owner by ID. `Set` takes the value directly, even though the model stores `OwnerID` as `*int64`. `UpdateOne` returns `sql.ErrNoRows` when the row is missing or hidden.

```go
err = monitors.UpdateOne(ctx, ids[0], dashboard.Monitors().OwnerID.Set(42))
```

To remove the owner, use `SetNull()`. It writes SQL NULL. `Set(0)` stores the number zero.

```go
err = monitors.UpdateOne(ctx, ids[0], dashboard.Monitors().OwnerID.SetNull())
```

Apply different changes to different keys in one transaction. A failure rolls back the batch.

```go
edited, err := monitors.UpdateEach(ctx,
	monitors.Edit(ids[0], dashboard.Monitors().Enabled.Set(true)),
	monitors.Edit(ids[1], dashboard.Monitors().LastStatus.Set("up")),
)
```

Use a complete record for [lifecycle callbacks](#when-hooks-run). `Save` inserts when a generated ID is unset. An existing key must match a visible row.

```go
current, err := monitors.ByID(ctx, ids[0])
if err == nil {
	current.LastStatus = "up"
	err = monitors.Save(ctx, &current)
}
```

For different values per key, use `UpdateEach`. For the same change across many keys, use `WhereIDs` and one `Update`. For a replacement and an increment in the same statement, [combine typed assignments](#defaults-and-concurrent-edits).

Filtered updates require a predicate. They return the driver's affected count. MySQL can report zero when a write leaves the value unchanged.

## Handle Conflicts

The [example schema](../dashboard/schema.sql) declares `monitors.name` unique. Check the unique constraint in your own schema before using that field as a conflict target.

Find a monitor by a unique name. Defaults apply only when creating the row.

```go
service, err := monitors.OnConflict(dashboard.Monitors().Name).FindOrCreate(ctx,
	dashboard.Monitor{Name: "Checkout", Enabled: false})
```

Ignore a duplicate on the named key and insert the missing monitor.

```go
incoming := []dashboard.Monitor{{Name: "Checkout"}, {Name: "Worker"}}
err = monitors.OnConflict(dashboard.Monitors().Name).InsertOrIgnore(ctx, incoming)
```

Replace only the named fields on a conflict. For a compound unique index, include every key column in index order.

```go
err = monitors.OnConflict(dashboard.Monitors().Name).
	Replace(dashboard.Monitors().Enabled, dashboard.Monitors().LastStatus).
	Upsert(ctx, incoming)
```

Read the stored row on the same writer before commit. The typed conflict target binds both the key and the replacement fields.

```go
saved, err := monitors.
	OnConflict(dashboard.Monitors().Name).
	Replace(dashboard.Monitors().Enabled).
	UpsertReturning(ctx, dashboard.Monitor{Name: "Worker", Enabled: true})
```

Bulk upserts skip per-record create hooks. See [competing indexes and concurrent writers](../integration/contention_test.go) before relying on a particular statement count.

On a model without a soft-delete column, a filtered delete removes matching rows. Use `DeleteRecord` when per-record callbacks must run.

```go
removed, err := monitors.WhereID(saved.ID).Delete(ctx)
```

## Defaults and Concurrent Edits

For the [catalog schema](../integration/catalog/schema.sql), start with `accounts := db.Query[catalog.Account]()`. The session applies [tenant policy](../integration/catalog_test.go) for tenant 1. The database supplies a default version of 1.

Ask the database to supply a default and return the stored value. Use `accounts.Defaults(catalog.Accounts().Version).Insert(ctx, &account)` when you only need the generated identity.

```go
accounts := db.Query[catalog.Account]()
account, err := accounts.Defaults(catalog.Accounts().Version).InsertReturning(ctx,
	catalog.Account{TenantID: 1, Name: "Operations"})
```

Increment a counter in the same statement as a replacement. Floating-point fields also accept fractional increments such as `reading.Temperature.Add(0.25)`. This avoids a read followed by a stale write.

```go
change := catalog.Accounts().Name.Set("Platform").And(catalog.Accounts().Version.Add(1))
changed, err := accounts.WhereID(account.ID).Update(ctx, change)
```

Require a known revision. A stale revision returns `orm.ErrConflict`. A successful edit increments the revision.

```go
err = accounts.AtVersion(catalog.Accounts().Version, 2).
	UpdateOne(ctx, account.ID, catalog.Accounts().Name.Set("Infra"))
```

For a single total, use the numeric column directly. `Sum` returns a pointer to the column's value type. `versions.Avg(ctx)` returns a `*float64`. Both return nil if every value is NULL or no row matches.

```go
versions := catalog.Accounts().Version.From(accounts)
total, err := versions.Sum(ctx)
```

For several aggregates in one statement, put the sum in `SumVersion` and the average in `AvgVersion`. Use a pointer or `sql.Null[T]` for a grouped measure that can return SQL NULL. The [catalog](../integration/catalog) session exposes only the authorized tenant.

```go
type Versions struct {
	TenantID   int64
	SumVersion int64
	AvgVersion float64
}
a := catalog.Accounts()
stats, err := accounts.Report[Versions]().
	GroupBy(a.TenantID).
	Sum(a.Version).
	Avg(a.Version).
	All(ctx)
```

## Edit Relationships and Composite Keys

Insert two tags with assigned string keys and attach both to the account.

```go
tags := db.Query[catalog.Tag]()
err = tags.InsertMany(ctx, []catalog.Tag{
	{ID: "api", TenantID: 1}, {ID: "ops", TenantID: 1},
})
if err == nil {
	err = account.EditTags(db).Attach(ctx, "api", "ops")
}
```

Use the generated key to look up a single join row. `WhereIDs` also accepts a slice of these keys and preserves the pairs.

```go
key := catalog.MembershipKey{AccountID: account.ID, TagID: "ops"}
link, err := db.Query[catalog.Membership]().ByID(ctx, key)
```

Create a one-to-one child and load the inverse relationship alongside the tag collection.

```go
_, err = accounts.InsertRelated(ctx, account.ID,
	catalog.Account{}.WithProfile(), catalog.Profile{TenantID: 1})
```

The profile is a pointer. The many-to-many tags are a slice.

```go
loaded, err := accounts.WithProfile(catalog.Profile{}.WithAccount()).
	WithTags().ByID(ctx, account.ID)
```

Replace the visible links. Detaching a tag leaves the tag itself in place.

```go
links := account.EditTags(db)
err = links.Replace(ctx, "ops")
```

Remove one link or use `links.Clear(ctx)` to remove all visible links.

```go
err = links.Detach(ctx, "ops")
```

## Delete and Restore

On a soft-deletable model, ordinary reads exclude deleted rows. Tenant restrictions still apply.

```go
deleted, err := accounts.WhereID(account.ID).Delete(ctx)
```

Read the deleted record through the same tenant scope.

```go
archived, err := accounts.OnlyDeleted().ByID(ctx, account.ID)
```

Restore the row by key.

```go
restored, err := accounts.WhereID(archived.ID).Restore(ctx)
```

## Reuse Prepared Statements

On MySQL and MariaDB, GoForj ORM can reuse a prepared statement when you repeat a parameterized model read on the same pool. The first read goes through the driver. Later reads bind fresh values. The ORM never caches rows.

Automatic reuse holds up to 16 statements per pool and 128 per process. Each connection can prepare its own copy. If your server limits prepared statements or your driver handles reuse, call `db = db.WithoutAutomaticStatementReuse()` before passing the session to your services. See [statement lifetimes](../SESSIONS.md#reuse-statements-across-requests) for cleanup and transaction behavior.

To set your own capacity and control cleanup on any supported database, create an explicit cache at startup. Pass `cached` to your services and call `closeCache` at shutdown after requests finish.

```go
cached, closeCache := db.WithStatementCache(64)
defer closeCache()

row, err := cached.Query[catalog.Account]().ByID(ctx, account.ID)
```

This session keeps the first 64 combinations of SQL text and database pool. Additional queries run directly. Each pool can prepare a statement on multiple connections. Closing the cache leaves your pools and the original `db` open.

Measure with your driver and workload. Reuse helps most when the driver prepares the same statement on every call. Use a session without a cache for SQL that your driver cannot prepare.

## Transactions and Locks

Transactions bypass the pool cache. To reuse statements inside a transaction, call `Prepared` on the transaction session. A nested transaction uses a savepoint. Return an error to roll back its work.

```go
err = db.Transaction(ctx, func(tx orm.DB) error {
	return tx.Prepared(4, func(session orm.DB) error {
		_, err := session.Query[catalog.Account]().ByID(ctx, account.ID)
		return err
	})
})
```

Roll back a trial edit while letting the outer transaction continue. Propagate unexpected errors to roll back the outer transaction too.

```go
discard := errors.New("discard trial edit")
err = db.Transaction(ctx, func(tx orm.DB) error {
	err := tx.Transaction(ctx, func(trial orm.DB) error {
		if err := trial.Query[catalog.Account]().
			UpdateOne(ctx, account.ID, catalog.Accounts().Name.Set("Trial")); err != nil {
			return err
		}
		return discard
	})
	if errors.Is(err, discard) {
		return nil
	}
	return err
})
```

Share a caller-owned transaction with `database/sql` or [sqlc](../integration/sqlc_test.go). The caller controls commit and rollback.

```go
tx, err := pool.BeginTx(ctx, nil)
if err == nil {
	defer tx.Rollback()
	_, err = db.BindTx(tx).Query[catalog.Account]().ByID(ctx, account.ID)
	if err == nil {
		err = tx.Commit()
	}
}
```

On PostgreSQL or MySQL, acquire row locks in a writer transaction. Process the rows before the callback returns. SQLite rejects this query.

```go
err := db.Transaction(ctx, func(tx orm.DB) error {
	pending := tx.Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
	rows, err := pending.Sort(dashboard.Monitors().ID.Asc()).ForUpdate().SkipLocked().Limit(8).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := pending.UpdateOne(ctx, row.ID, dashboard.Monitors().Enabled.Set(false)); err != nil {
			return err
		}
	}
	return nil
})
```

Use `NoWait()` in place of `SkipLocked()` to fail on contention. See [competing writers](../integration/contention_test.go) and [transaction isolation](../SESSIONS.md).

With Docker running, test these locks and the portable read and write examples on a disposable server. Run either command from the repository root.

```bash
./scripts/test-postgres ./integration -run TestCookbook
./scripts/test-mysql ./integration -run TestCookbook
```

## Tables without Keys

A generated append-only model exposes reads and inserts without inventing an ID. This example uses the same [mapping](../integration/cookbook_test.go) directly. Both identical events survive.

Append duplicate events without assigning a primary key.

```go
events := orm.AppendOnly(db, &mapping)
event := Event{Source: "worker", Message: "retry"}
err := events.InsertMany(ctx, []Event{event, event})
```

Count duplicates by their mapped source column.

```go
counts, err := events.GroupBy(source).Count(ctx)
```

Opt into filtered cleanup with `//orm:keyless` on a generated model. The equivalent explicit binding below deletes **both** matches.

```go
deleted, err := orm.Keyless(db, &mapping).Filter(source.Eq("worker")).Delete(ctx)
```

## Route a Read

[Configure your resolver](../SESSIONS.md#route-before-querying) or tenant policy before choosing a shard. A shard key alone does not add a tenant predicate. See the [tenant policy](../integration/catalog_test.go) and [table routing tests](../integration/db_test.go).

With two open pools, send a read to the primary when it must observe the last write.

```go
routed := orm.Open(primary, orm.Config{
	Dialect: orm.SQLite,
	Resolve: orm.Replicas(primary, reader),
})
latest, err := routed.Primary().Query[dashboard.Monitor]().ByID(ctx, 1)
```
