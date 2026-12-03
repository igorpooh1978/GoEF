# PostgreSQL billing Refund and ApplyRefund

[GoEF issue #46](https://github.com/igorpooh1978/GoEF/issues/46). Default baseline `5aaf0e6964c5f8fa66c959e76b951d3aff50bd4f`. This stacked change uses [#45](https://github.com/igorpooh1978/GoEF/pull/45) at `da30b0e5abfce53e91009fa9adb4dba45ceee3b8`. HockeyTeamPortal reference `48c1ef78c31afed6505744b6f1ff3207c67d0f0a`, `backend/go/internal/billing/repository/postgres.go` and `queries.go`. All tracked changes are in GoEF.

## Contract

The operator path locates the payment by local UUID, locks the team and payment, validates the amount and checks that the payment settled. An already-refunded payment returns a conflict. The verified provider refund path locates the payment by provider ID, matches amount and currency, and accepts an already-refunded notification without a new write. A matching notification for a pending payment returns an error so a later delivery can be processed after settlement.

For a positive-month payment, both paths lock the subscription and resolve the credited interval before a synchronous sender runs. The refund subtracts the exact duration of a known positive interval from the current expiry, preserving time credited later. Reaching or passing the resulting expiry makes the subscription expired. Historical data is eligible only when one renewal and one payment unambiguously match the subscription, actor and application time. An unknown period keeps the term and records `TEAM_SUBSCRIPTION_REFUND_PERIOD_UNKNOWN`. Renewal history is retained. The next refund detects the committed marker under the payment lock and leaves the original audit intact.

The [fixture](../../../providers/postgres/billing_refund_workflow_test.go) uses `postgres.BeginTx` at Read Committed, `Tx.Scan` for row locks, `Tx.ReadTransaction` for the parameterized historical lookup and ordered `Tx.Exec` for writes. The production portal uses `pgx.Batch` and a provider API. The test sender runs in-process, and a database rollback concerns local writes. The fixture uses an already verified callback for recovery after an acknowledged sender and a failed local write. External delivery, provider idempotency windows and wire batching are outside the GoEF fixture.

The PostgreSQL 16 row locking and Read Committed contracts determine how a waiter continues after the first transaction commits. The same row-lock clauses and native GoEF transaction are exercised in the [preceding Apply fixture](POSTGRES_BILLING_APPLY.md). The public Firecrawl documentation probe at 13:15:20 UTC on 2026-12-03 returned the official 16.15 release, PostgreSQL 16 row locking, Read Committed, transaction rollback and date/time arithmetic documentation (`VERSION_MATCH_PASS`, Firecrawl 3.42.0, MCP 2025-06-18). EF Core's commit recovery guidance likewise distinguishes an unknown commit from a confirmed rollback. [PostgreSQL 16.15 release](https://www.postgresql.org/docs/16/release-16-15.html) | [Row locks](https://www.postgresql.org/docs/16/explicit-locking.html#LOCKING-ROWS) | [Read Committed](https://www.postgresql.org/docs/16/transaction-iso.html#XACT-READ-COMMITTED) | [Backend blockers](https://www.postgresql.org/docs/16/functions-info.html#FUNCTIONS-INFO-SESSION-TABLE) | [pgx 5.13.0](https://github.com/jackc/pgx/blob/v5.13.0/tx.go) | [EF Core commit recovery](https://learn.microsoft.com/en-us/ef/core/miscellaneous/connection-resiliency#transaction-commit-failure-and-the-idempotency-issue).

## Live cases

| Scenario | What the test asserts |
| --- | --- |
| S01 - replay | Repeated operator and provider refunds on a settled payment leave the first refund time, credited term and audit unchanged. The operator conflict and provider acknowledgment are distinct outcomes. |
| S02 - concurrency | Server blocking identifies concurrently dispatched refund sessions. Duplicate operator refunds call the sender once, and mixed and duplicate provider calls produce one audit. Distinct settled payments remove their own duration and commit two refund audits. |
| S03 - duration | Explicit and historical periods cover month-end credit, later periods, exact expiry and unknown or ambiguous history. The tests verify duration and status through an independent connection. |
| S04 - guards | Missing/mismatched snapshots and nonrefundable payments cannot mutate state. A missing subscription prevents the sender call, and a sender error leaves local changes untouched. A callback for a pending payment can succeed after a later settlement and delivery. |
| S05 - audited rollback | The database rejects the audit after earlier writes execute on the same connection. No refund marker or reduced subscription persists. A later verified callback reconciles once. |

[Scenario specification](../../../specs/features/transactions/portal-billing-refund.feature).

## Reproduce

Go 1.27.4 and GoEF pgx v5.13.0. The Docker image `postgres:16.15-alpine` resolved to `sha256:aa6cb33cf4c19c765cefcf48d96176258800870a9a1e930ad126200f9d825139`. The runner validates its loopback fixture marker and `server_version_num=160015` before using an isolated schema.

```powershell
python -B providers/postgres/testdata/portal_postgres.py --run '^(TestPortalBillingRefund|TestBillingRefundNativeCharacterization)$' --count 5
python -B providers/postgres/testdata/portal_postgres.py --run '^(TestPortalBillingApply|TestBillingApplyNativeCharacterization)$'
go -C providers/postgres test -mod=readonly ./...
go -C providers/postgres vet -mod=readonly ./...
go test -mod=readonly -shuffle=on ./...
python -B test/bootstrap/verify.py
```

The direct pgx characterization independently verifies rollback after an audit rejection. On a Linux host with cgo and a C compiler, use the same runner with `--race`.

```bash
python -B providers/postgres/testdata/portal_postgres.py --run '^TestPortalBillingRefund$' --race --count 5
```

The existing native-driver, production-adapter, relational query and billing query matrix passed on PostgreSQL 16.15, SQLite 3.54.1, MySQL 8.4.13.1 and SQL Server 2022 CU28 Developer 16.0.4325.4. The matrix runs 19 cases on each engine. This issue adds no production statements.

```powershell
python -B test/conformance/lab/driver_run.py postgres --profile postgres-16.15 --production-adapters --relational-query --billing-queries
python -B test/conformance/lab/driver_run.py sqlite mysql sqlserver --production-adapters --relational-query --billing-queries --accept-sqlserver-eula
```

## Regression controls

On Go 1.27.4 and PostgreSQL 16.15, temporary Go overlays independently changed only the refund adapter. Calendar subtraction made S03 compute January 28 instead of January 31. Picking the first of multiple historical rows made S03 shorten an ambiguous refund. Omitting the refund marker made both S01 entry-point cases fail their durable-state assertions. Each command exited 1 at the intended assertion. The original source was preserved.

## Original portal characterization

The original portal tests ran from a tracked-only export of `48c1ef78c31afed6505744b6f1ff3207c67d0f0a`. It used Go 1.27.4, pgx v5.12.0 and an independently provisioned PostgreSQL 16.15 container. Four top-level contract tests passed, with 24 PASS events including subtests and no failures or skips. They cover operator refund guards, provider callback verification and replay, credited periods, legacy schema and lifecycle. The export and test container were removed. The portal working copy and Git state were preserved.

```powershell
go test -json -count=1 -timeout=4m -mod=readonly -run '^TestBilling(HTTPPostgres|RefundCreditedPeriodPostgres|PeriodsSchemaUpgradeWithRuntimeRolePostgres|LifecyclePostgres)$' ./test/contract
```

This command ran from the exported `backend/go` module with `SCHEMA_TEST_DATABASE_URL` bound to the disposable container. This issue changes no production code or dependency. Adding the current GoEF PostgreSQL module to the portal would select pgx v5.13.0 through Go module version selection.
