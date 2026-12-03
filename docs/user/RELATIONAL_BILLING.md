# Typed billing queries and transactions

Use `linq/queryable` with the PostgreSQL, SQLite, MySQL or SQL Server provider's `Compiler`. This guide uses the billing and audit schema exercised by the [HockeyTeamPortal acceptance fixture](../../providers/postgres/portal_queryable_integration_test.go). [GoEF #40](https://github.com/igorpooh1978/GoEF/issues/40)

| GoEF query | Portal statement |
| --- | --- |
| Read price and currency by tariff code | Billing repository `tariffQuery`, a projection of `billing_tariffs` filtered by `Code`. |
| Ordered active plan list | Platform repository `plans`, filtered on `IsActive` and ordered by `Code`. The separate public billing tariff listing uses `SortOrder`. |
| Two filters | Team administration repository `plan`, filtered by both `Code` and `IsActive`. |
| Read a subscription with its plan | Team administration repository `subscription` and billing repository `lockSubscription` join `team_subscriptions.PlanId` to `subscription_plans.Id` and filter by `TeamId`. |
| One transaction for a change, audit and outbox | Billing repository `Apply` extends the subscription, records an audit event and queues a billing notification. The fixture exercises these writes as one atomic unit. |

## Filter, sort and return selected columns

Import `model`, `linq/queryable` and `providers/postgres` from `github.com/igorpooh1978/GoEF`. The backend can wrap an existing application pool with `postgres.New(stdlib.OpenDBFromPool(pool))`. The application owns the pgx pool and the `database/sql` wrapper.

```go
type BillingTariff struct {
    Code       string
    PriceMinor int64
    Currency   string
}
type Money struct {
    PriceMinor int64
    Currency   string
}

mapped, err := model.Map(model.Struct[BillingTariff](
    "BillingTariff", []string{"Code"}, model.ToTable("billing_tariffs"),
))
if err != nil {
    return err
}
tariffs := queryable.Table[BillingTariff](mapped.Entities()[0])
code := queryable.Field[BillingTariff, string](tariffs, "Code")
price := queryable.Field[BillingTariff, int64](tariffs, "PriceMinor")
currency := queryable.Field[BillingTariff, string](tariffs, "Currency")
compiler := postgres.Compiler{Schema: "public"}

read, err := queryable.Select[Money](compiler,
    queryable.From(tariffs).Where(queryable.Equal(code, "month")),
    queryable.Project(price, "PriceMinor"),
    queryable.Project(currency, "Currency"),
)
if err != nil {
    return err
}
money, found, err := read.Fetch(ctx, backend)
```

With the same mapping pattern for `subscription_plans`, compose an active-code filter or an ordered list. Here `planCode` and `active` are columns of the mapped `plans` source.

```go
activePlans := queryable.From(plans).
    Where(queryable.Equal(active, true)).
    OrderBy(queryable.Asc(planCode))
specificPlan := activePlans.Where(queryable.Equal(planCode, "month"))

list, err := queryable.Select[PlanSummary](compiler, activePlans,
    queryable.Project(planCode, "Code"),
    queryable.Project(planPrice, "MonthlyPriceMinor"),
)
if err != nil {
    return err
}
summaries, err := list.List(ctx, backend)
```

`List` buffers the entire result and returns a non-nil empty slice when no rows match. `Fetch` requests at most two rows from the engine and reports `goeferr.ErrMultipleResults` if both exist. Both return detached values and discard partial output on error. Use `ListSessionNeutral` or `FetchSessionNeutral` for explicitly [reviewed session-neutral reads](../../providers/README.md#reuse-after-a-reviewed-read).

Each `Where` appends an equality that combines with earlier predicates through SQL `AND`. `EqualNullable` compares a nullable column to a supplied non-null value. Each `OrderBy` appends sort keys in order of precedence. Collation, SQL NULL sort order and ties follow the engine. Supply a unique last sort key when order must be deterministic for ties.

## Join a team subscription to its plan

Map both relations. The portal uses UUID columns for the keys. Use a typed `model.UUID` field for `PlanID`, `TeamID` and the plan's `ID`, with explicit `model.ColumnName` mapping for, for example, `TeamId`. Parse the canonical ID at the application boundary with `model.ParseUUID`.

```go
type SubscriptionPlan struct {
    Status   string
    PlanCode string
}

joined := queryable.InnerJoin(queryable.From(subscriptions), subscriptionPlanID, planID).
    Where(queryable.Equal(subscriptionTeamID, teamID))

subscription, err := queryable.Select[SubscriptionPlan](compiler, joined,
    queryable.Project(subscriptionStatus, "Status"),
    queryable.Project(planCode, "PlanCode"),
)
if err != nil {
    return err
}
current, found, err := subscription.Fetch(ctx, backend)
```

Join columns must have the same Go key type and belong to the participating sources. A SQL NULL join key has no match. The plan selects only the declared columns. Keep application-specific lock statements, such as the portal's `FOR UPDATE OF s`, on the transaction's existing `Scan` path.

For the left-joined payment details and cursor-based expired trial lookup, see [Payment lookups and expired checkout pages](BILLING_PAYMENT_QUERIES.md).

## Read and write in the same transaction

Start with `postgres.BeginTx(ctx, pool, sql.TxOptions{})` for a native pgx pool. Invoke the typed terminal on the returned transaction. Use existing `Exec`, `Scan` or `SaveChanges` for writes and lock statements. Return any mutation error so the operation can roll back.

```go
tx, err := postgres.BeginTx(ctx, pool, sql.TxOptions{})
if err != nil {
    return err
}
defer tx.Close()

if _, err := tx.Exec(ctx, extendSQL, subscriptionID, validUntil, now); err != nil {
    return err
}
updated, found, err := subscription.FetchTx(ctx, tx)
if err != nil {
    return err
}
if !found {
    return sql.ErrNoRows
}
if _, err := tx.Exec(ctx, auditSQL, auditID, teamID, subscriptionID, updated.Status, details); err != nil {
    return err
}
if _, err := tx.Exec(ctx, outboxSQL, messageID, teamID, subscriptionID); err != nil {
    return err
}
return tx.Commit()
```

Use the application's parameterized SQL for the write constants. For a caller-owned pgx transaction, use `postgres.NewExternal(nativeTx)` and pass its enlisted participant to `FetchTx` or `ListTx`. The caller commits or rolls back the pgx handle. For `database/sql`, use `transaction.BeginWithOptions` or `transaction.NewExternalWithDialect` with the matching dialect. The generic `database/sql` transaction identifies cancellation, lifecycle and materialization errors and reports unmatched native SQL failures as unknown driver errors. [Transaction lifecycle](TRANSACTIONS.md)

## Types and versions

| Go field | PostgreSQL | SQLite | MySQL | SQL Server |
| --- | --- | --- | --- | --- |
| `model.UUID` | `uuid` | `TEXT` | `char(36)` | `uniqueidentifier` |
| `json.RawMessage` | `jsonb` | `TEXT` | `json` | `nvarchar(max)` |

Pointer fields represent SQL NULL. For JSON, `nil` in a `*json.RawMessage` is SQL NULL. A non-nil pointer can carry JSON `null`, an empty object `{}`, or an empty array `[]`. Read JSON as raw bytes and use `json.Decoder.UseNumber` when decoding to untyped values. PostgreSQL 16 stores UUIDv7 generated by the application. Billing prices use `int64` or `*int64` in minor units. These queries use integer storage and JSONB, so they require no array or new `numeric` codec.

GoEF uses Go 1.27.4 and already pins pgx v5.13.0. HockeyTeamPortal at the inspected revision pins v5.12.0. Go module version selection will resolve pgx to at least v5.13.0 when the GoEF PostgreSQL module is added. Re-run the portal integration suite with the resolved driver when adopting it.

Select the core module and the PostgreSQL module from the same GoEF revision. The published `v0.2.0-alpha.1` predates this API. For a local checkout, put the portal module, GoEF root and GoEF's `providers/postgres` module in one Go workspace. When a matching revision is published, select both module paths together.

## Run the conformance checks

From the repository root, use Go 1.27.4 and a Linux Docker daemon.

```text
python -B providers/postgres/testdata/portal_postgres.py
python -B test/conformance/lab/driver_run.py postgres --profile postgres-16.15 --relational-query
python -B test/conformance/lab/driver_run.py sqlite mysql sqlserver --relational-query --accept-sqlserver-eula
```

The [test evidence](../evidence/W008/RELATIONAL_BILLING.md) records the exact profiles, Portal fixture and commands. The [four-provider conformance fixture](../../test/conformance/driverlab/relational_query_test.go) uses the same query structure with each dialect.
