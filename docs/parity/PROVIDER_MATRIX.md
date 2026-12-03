# Required provider matrix

The W000 baseline tracked **four mandatory real-engine cells** and recorded **0 of 4** runtime passes at that checkpoint. The native-client smoke lab subsequently passed **4 of 4** isolated engine cells. Scope-specific results for newer code follow the baseline table. [W000 #1](https://github.com/igorpooh1978/GoEF/issues/1) · [Smoke evidence](../evidence/W002/LAB_SMOKE.md)

| Engine and provisional version | Candidate Go driver | Required fixture and identity | Documentation MCP smoke | Runtime |
| --- | --- | --- | --- | --- |
| [PostgreSQL 18.7](../providers/POSTGRESQL.md) | `github.com/jackc/pgx/v5` v5.13.0 | Server with pinned image digest, disposable database/schema, server and driver version, search path, collation and time zone | Lookup and exact 18.7 release identity passed in the [standalone check](../evidence/W000/MCP_EXACT_RELEASES.md) for [#10](https://github.com/igorpooh1978/GoEF/issues/10). | NOT RUN |
| [SQLite 3.54.1](../providers/SQLITE.md) | `modernc.org/sqlite` v1.63.0 | Actual embedded SQLite source ID and compile options, isolated file, separate connections, WAL and rollback journal coverage, explicit FK settings | Lookup and scoped exact source identity passed [#8](https://github.com/igorpooh1978/GoEF/issues/8). | NOT RUN |
| [SQL Server 2022 CU28 (16.0.4325.4)](../providers/SQLSERVER.md) | `github.com/microsoft/go-mssqldb` v1.11.0 | Supported architecture and edition, pinned server artifact, disposable database, compatibility level, collation and isolation settings | Lookup and scoped exact build identity passed [#6](https://github.com/igorpooh1978/GoEF/issues/6). | NOT RUN |
| [Oracle MySQL 8.4.13.1 LTS](../providers/MYSQL.md) | `github.com/go-sql-driver/mysql` v1.10.0 | Exact release and artifact digest, disposable InnoDB database, SQL mode, collation, time zone and isolation settings | Lookup and exact 8.4.13.1 release identity passed in the [standalone check](../evidence/W000/MCP_EXACT_RELEASES.md) for [#11](https://github.com/igorpooh1978/GoEF/issues/11). | NOT RUN |

The [version-compatibility matrix](ENGINE_COMPATIBILITY.md) tracks the lower engine profiles, driver pins and feature gates. The [local driver suite](../evidence/W002/DRIVER_GHERKIN.md) provides separate native Go-driver evidence.

The scalar-binding fixture creates a table from the Go model's physical type declarations and checks the engine catalog and values on the selected profiles. [Scalar scenario](../../specs/features/model/model-type-001.feature) · [Type binding evidence](../evidence/W003/PROVIDER_TYPE_BINDING.md)

The Code First decimal fixture checks physical precision, scale, nullability and exact values, including a SQL NULL on the nullable field. [Decimal field profile results](../evidence/W003/DECIMAL_FIELD_BINDING.md)

The ordered `SaveChanges` fixture checks partial-write recovery, preservation of earlier writes, acceptance of staged values after commit and preflight rejection for unusable recovery settings. [SaveChanges profile results](../evidence/W005/SAVE_CHANGES.md)

The optional session-neutral read scenarios exercise all four adapters. They check physical connection reuse after clean completion and retirement after ordinary SQL, cancellation, errors and incomplete streams. PostgreSQL also has a dedicated native pgx pool and benchmark fixture. [Four-provider evidence](../evidence/W002/FOUR_PROVIDER_SESSION_REUSE.md) · [PostgreSQL pool and benchmark](../evidence/W002/POSTGRES_SESSION_REUSE.md)

PostgreSQL 18.7 with pgx v5.13.0 also has source evidence for the transactional migration executor, the native pgx transaction API, and the typed equality projection. Those results apply to the specified contracts and database profile. [Migrations](../evidence/W006/POSTGRES_MIGRATIONS.md) · [Native transactions](../evidence/W005/POSTGRES_NATIVE_TRANSACTIONS.md) · [Typed equality read](../evidence/W008/POSTGRES_EQUALITY_READ.md)

The relational billing fixture compares a shared GoEF query with each native driver on PostgreSQL 16.15, SQLite 3.54.1, MySQL 8.4.13.1 and SQL Server 2022 CU28. It covers bound filters, joins, ordering, transaction affinity and UUID/JSON values. The separate portal fixture checks atomic writes with native pgx. [Scoped evidence](../evidence/W008/RELATIONAL_BILLING.md)

The payment lookup and expired checkout suites check left-join null extension, coalesce, SQL comparisons and canonical UUID pagination on all four adapters. The PostgreSQL 16.15 fixture also runs EF Core/Npgsql and direct pgx over the same seed. [Billing query evidence](../evidence/W008/BILLING_PAYMENT_QUERIES.md)

The PostgreSQL 16.15 billing transaction fixtures use native pgx v5.13.0 to check replay, blocking sessions, deduplication and committed results. Refund cases include duration arithmetic for explicit and historical credits, and inject a late audit error to verify rollback. [Apply evidence](../evidence/W005/POSTGRES_BILLING_APPLY.md) | [Refund evidence](../evidence/W005/POSTGRES_BILLING_REFUND.md)

## Acceptance per version

| Suite | Required proof | W000 execution |
| --- | --- | --- |
| Shared runtime and query | Real CRUD and materialization, key generation, parameter binding, query semantics, typed unsupported behavior, comparison against reference cases where feasible | 0/4 |
| Transactions and errors | Commit/rollback state, isolation, connection affinity, external ownership and savepoints, cancellation and cleanup, native constraint/lock classifications and ambiguous outcome behavior | 0/4 |
| Migrations | Library API, Up/Down or explicit irreversible handling, drift and checksums, locking, interruption/recovery and persisted schema, data and history | 0/4 |
| Provider-specific contracts | PostgreSQL concurrent DDL, SQLite rebuild, SQL Server transaction states and MySQL implicit commits, plus version/capability negatives | 0/4 |

Record the exact integrated SHA, environment, engine/driver identity and settings, Gherkin IDs, executable test and result for every claimed capability. Inspect database state as well as emitted SQL. The minimum statement coverage is 95% in each owned executable module and provider. Measure the denominator when implementation exists. Track behavioral, negative, race, fault, security, and performance evidence separately, including any reviewed capability exception and its test. Claims roll up only when each advertised engine/version and driver cell has passed.

Use the [provider development workflow](../providers/PROVIDER_DEVELOPMENT.md) for coverage details and the [MCP report](../evidence/W000/MCP_REPORT.md) for the source lookup evidence. See the [W002 lab design](../development/CONFORMANCE_LAB.md) and [candidate artifact evidence](../evidence/W002/TEST_LAB_DESIGN.md) for image digests, driver sums and planned run gates.
