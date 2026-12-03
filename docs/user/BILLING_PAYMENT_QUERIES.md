# Payment lookups and expired checkout pages

The examples use the schema from the HockeyTeamPortal billing repository. The same typed query shapes work with the PostgreSQL, SQLite, MySQL and SQL Server compilers. [Issue #42](https://github.com/igorpooh1978/GoEF/issues/42)

## Look up a payment

Map the payment, team and tariff sources as shown in the [relational query guide](RELATIONAL_BILLING.md). Use `model.UUID` for the database identifiers. In this example the payment and team key descriptors both carry `model.UUID`, and the two tariff code descriptors both carry `string`.

```go
type PaymentDetails struct {
    ID          model.UUID
    TeamName    string
    TariffTitle string
    RawTitle    *string
}

q := queryable.InnerJoin(queryable.From(payments), paymentTeamID, teamID)
q = queryable.LeftJoin(q, paymentTariffCode, tariffCode)

read, err := queryable.Select[PaymentDetails](compiler,
    q.Where(queryable.Equal(paymentTeamID, team), queryable.Equal(paymentID, id)),
    queryable.Project(paymentID, "ID"),
    queryable.Project(teamName, "TeamName"),
    queryable.CoalesceProject(tariffTitle, paymentTariffCode, "TariffTitle"),
    queryable.Project(tariffTitle, "RawTitle"),
)
if err != nil {
    return err
}
details, found, err := read.Fetch(ctx, backend)
```

This is the team-scoped form of the portal's `paymentQuery`. To look up a payment by its ID alone or by the provider payment ID, supply the matching filter before compiling. The full portal projection uses the same API with the other mapped fields. For example, project `AmountMinor` to an `int64` and optional payment timestamps to `*time.Time`.

The left join preserves the payment when the tariff row is absent. `CoalesceProject` emits SQL `COALESCE`, so the tariff code supplies the display title if the joined title is NULL. Both coalesce descriptors carry the same Go type. A direct projection from the left-joined source uses a pointer to represent an unmatched row, even when the underlying column is declared `NOT NULL`. Use `FetchTx` to read on an existing transaction. Application-specific row locks can use the existing transaction `Scan` API.

## Page expired trial checkouts

Use the payment ID as the unique cursor of the result. The descriptors below refer to `billing_payments` and `team_subscriptions`. `after` has type `*model.UUID`. Parse a supplied cursor with `model.ParseUUID` and pass nil for the first page.

```go
type Checkout struct {
    ID                model.UUID
    ProviderPaymentID string
}

q := queryable.InnerJoin(queryable.From(payments), paymentTeamID, subscriptionTeamID).
    Where(
        queryable.Equal(subscriptionStatus, "Trial"),
        queryable.NotEqual(subscriptionBillingMode, "Complimentary"),
        queryable.LessThan(subscriptionValidUntil, cutoff),
        queryable.Equal(paymentStatus, "Pending"),
    )
q = queryable.PageAfterUUID(q, paymentID, after, pageSize)

read, err := queryable.Select[Checkout](compiler, q,
    queryable.Project(paymentID, "ID"),
    queryable.Project(providerPaymentID, "ProviderPaymentID"),
)
if err != nil {
    return err
}
page, err := read.List(ctx, backend)
```

The cursor is exclusive. A checkout with a deadline equal to the cutoff is excluded. GoEF binds the cutoff, filter values, cursor when supplied, and page size. A zero page size returns an empty page. `Fetch` also applies its two-row bound when a page limit is present.

`PageAfterUUID` replaces existing ordering with canonical UUID order. PostgreSQL uses native UUID comparison. The other dialects compare canonical lowercase UUID text under binary ordering for both the cursor and sort. This also handles SQL Server's different native `uniqueidentifier` order. SQLite and MySQL use dashed UUID text as in the provider type mappings. Text normalization can change index eligibility. The ordering contract requires a key unique in the filtered result.

## Verify the queries

The [test evidence](../evidence/W008/BILLING_PAYMENT_QUERIES.md) gives the provider matrix, EF versions and the PostgreSQL three-client comparison command.
