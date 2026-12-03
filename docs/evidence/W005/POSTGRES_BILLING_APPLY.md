# PostgreSQL billing Apply settlement

[GoEF issue #44](https://github.com/igorpooh1978/GoEF/issues/44). Default baseline `5aaf0e6964c5f8fa66c959e76b951d3aff50bd4f`. This stacked change uses [#43](https://github.com/igorpooh1978/GoEF/pull/43) at `e67095a2991129622d1de3fdd493ade8f2a2fb37`. The HockeyTeamPortal reference is `48c1ef78c31afed6505744b6f1ff3207c67d0f0a`. All changes are in GoEF.

## Contract and scope

The portal's provider-payment Apply path acquires row locks on the team, payment and subscription in that order. The payment's applied marker is checked under its lock. An applied payment can fill a missing provider reference without extending the subscription or repeating the audit. Outbox deduplication separately uses the unique pair `(ProviderConnectionId, DedupeKey)`. The renewal insert uses the unique subscription and period. The audit has no payment dedupe constraint in the source workflow.

The [GoEF test adapter](../../../providers/postgres/billing_apply_workflow_test.go) uses the prior billing projections, synthetic portal rows, `postgres.BeginTx` at Read Committed, `Tx.Scan` for the lock queries, `FetchTx` for the tariff and a transaction-bound list read for notification targets. Settlement changes run as ordered `Tx.Exec` calls through the same transaction. The portal sends the writes through `pgx.Batch`. Wire batching and performance are outside this fixture's scope. An independent pgx session inspects blocking and durable results.

PostgreSQL documents row locks and named `FOR UPDATE OF` targets, statement snapshot re-evaluation under Read Committed, blocking backend IDs and the unique arbiter for `ON CONFLICT`. These rules were checked via the public Firecrawl MCP at 12:45:49 UTC on 2026-12-03 (Firecrawl 3.42.0, MCP 2025-06-18, `VERSION_MATCH_PASS`) and against the PostgreSQL 16.15 source tag. [PostgreSQL 16.15 release](https://www.postgresql.org/docs/16/release-16-15.html) · [Row-level locks](https://www.postgresql.org/docs/16/explicit-locking.html#LOCKING-ROWS) · [SELECT locking clause](https://www.postgresql.org/docs/16/sql-select.html#SQL-FOR-UPDATE-SHARE) · [Read Committed](https://www.postgresql.org/docs/16/transaction-iso.html#XACT-READ-COMMITTED) · [Session information](https://www.postgresql.org/docs/16/functions-info.html#FUNCTIONS-INFO-SESSION-TABLE) · [ON CONFLICT](https://www.postgresql.org/docs/16/sql-insert.html#SQL-ON-CONFLICT) · [16.15 row-lock executor](https://github.com/postgres/postgres/blob/REL_16_15/src/backend/executor/nodeLockRows.c#L183).

The existing EF Core transaction contract also supports sharing a connection and transaction with direct database commands. GoEF uses its native pgx transaction adapter here. The .NET comparison for payment reads remains in [#42 evidence](../W008/BILLING_PAYMENT_QUERIES.md). [EF Core transactions](https://learn.microsoft.com/en-us/ef/core/saving/transactions#using-external-dbtransactions-relational-databases-only) · [pgx 5.13.0 transaction source](https://github.com/jackc/pgx/blob/v5.13.0/tx.go).

## Live cases

| Scenario | What the test asserts |
| --- | --- |
| S01 - sequential replay | Jan 31 advances to Feb 28 once. Renewal, audit and outbox stay unique. A missing RRN is filled once and its first recorded value is preserved. |
| S02 - concurrent duplicate | The second session is blocked by the first at the team statement. An observer sees no uncommitted changes. Both calls finish with one renewal, audit and outbox result for the eligible destination. |
| S03 - lock order | Independent lock holders and `NOWAIT` probes establish team then payment then subscription. `pg_stat_activity` and `pg_blocking_pids` confirm which backend blocks each stage. |
| S04 - existing outbox key | An independently seeded destination/key suppresses the matching insert while the renewal, payment marker and audit commit. A separate seeded period checks that another charge keeps one renewal interval. |
| S05 - real outbox failure | PostgreSQL returns SQLSTATE `23514` on the second outbox insert. The first insert and all four preceding settlement writes roll back. After the trigger is removed, an explicit new call settles once and produces one outbox row per destination. |
| S06 - guards | Missing/mismatched snapshots and nonterminal statuses add no side effects. Cancellation changes only the payment status. Tariff errors and a missing subscription prevent settlement. |
| S07 - concurrent distinct payments | Two pending payments for one team serialize and credit consecutive periods. Each contributes its own renewal, audit and outbox dedupe key. |
| S08 - notification routing | Package, provider flags, connection state and purpose, and team suspension determine eligible destinations. Payment and audit still commit. |

[Scenario specification](../../../specs/features/transactions/portal-billing-apply.feature).

## Reproduce

The fixture requires Go 1.27.4 and uses `postgres:16.15-alpine` at `sha256:aa6cb33cf4c19c765cefcf48d96176258800870a9a1e930ad126200f9d825139`, `server_version_num=160015`, and GoEF's pgx v5.13.0. It provisions a throwaway loopback database, checks its marker before creating an isolated schema and removes the container after the test.

```powershell
python -B providers/postgres/testdata/portal_postgres.py --run '^(TestPortalBillingApply|TestBillingApplyNativeCharacterization)$' --count 5
go -C providers/postgres test -mod=readonly ./...
go test -mod=readonly -shuffle=on ./...
python -B test/bootstrap/verify.py
```

The original portal characterization ran from a tracked-only export of the pinned portal source with Go 1.27.4 and that revision's pgx v5.12.0 against a separate PostgreSQL 16.15 container. It passed seven top-level contract tests and 32 PASS events including subtests, with no skips or failures. The tests include provider callback replay, concurrent callbacks with expired-trial cleanup, maintenance, lifecycle and refund periods. The portal working copy and Git state were preserved.

```powershell
go test -json -count=1 -timeout=4m -mod=readonly -run '^TestBilling(HTTPPostgres|ExpiredTrialCheckoutPostgres|UnavailableWithoutProviderKeys|MaintenancePostgres|RefundCreditedPeriodPostgres|PeriodsSchemaUpgradeWithRuntimeRolePostgres|LifecyclePostgres)$' ./test/contract
```

The original portal command ran from its exported `backend/go` module with `SCHEMA_TEST_DATABASE_URL` set to the disposable fixture. This PR changes no dependencies or production code. Integrating GoEF's current PostgreSQL module in the same Go module would select pgx v5.13.0 through Go module version selection.


## Regression controls

The direct pgx characterization verifies the outbox arbiter with an independently seeded row and checks rollback after a real `23514` error, independently of the GoEF adapter. With Go 1.27.4 and PostgreSQL 16.15, two isolated Go overlays changed just the settlement workflow source. Disabling the applied marker made S01 fail on a second extension and audit while outbox stayed unique. Removing the outbox conflict clause made S04 fail on the existing destination key. Both commands exited 1 at the expected assertions.

The existing driver, adapter, relational query and billing query matrix passed on PostgreSQL 16.15, SQLite 3.54.1, MySQL 8.4.13.1 and SQL Server 2022 CU28 Developer 16.0.4325.4. The matrix runs 19 cases on each engine. This issue adds no production statements. The base PR retains the existing production coverage obligations.

```powershell
python -B test/conformance/lab/driver_run.py postgres --profile postgres-16.15 --production-adapters --relational-query --billing-queries
python -B test/conformance/lab/driver_run.py sqlite mysql sqlserver --production-adapters --relational-query --billing-queries --accept-sqlserver-eula
```
