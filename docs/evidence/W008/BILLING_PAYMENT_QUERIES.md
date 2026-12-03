# Payment queries and checkout pagination

[GoEF issue #42](https://github.com/igorpooh1978/GoEF/issues/42). Default baseline `5aaf0e6964c5f8fa66c959e76b951d3aff50bd4f`. This stacked change uses the typed relational query support in [#41](https://github.com/igorpooh1978/GoEF/pull/41) at `f4691a6ded01a554661fdd00ab75334dba2d71f9`. HockeyTeamPortal source was inspected at `48c1ef78c31afed6505744b6f1ff3207c67d0f0a`. Fixtures use synthetic rows.

## Upstream contracts

- The pinned EF Core 10.0.15 relational visitor translates left joins to provider SQL and makes missing inner rows nullable. Its relational query path supports filtering before applying a page limit. GoEF uses typed direct-column projection and SQL NULL semantics. [Pinned relational translation](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/src/EFCore.Relational/Query/RelationalQueryableMethodTranslatingExpressionVisitor.cs) and [EF Core keyset pagination](https://learn.microsoft.com/en-us/ef/core/querying/pagination#keyset-pagination).
- PostgreSQL 16.15 compares native UUIDs byte by byte. SQL Server's native GUID ordering follows a different comparison rule. The GoEF cursor operator explicitly requests a common order and emits native PostgreSQL comparisons, binary canonical text comparisons for the other dialects, and matching sort expressions. [PostgreSQL 16.15 UUID implementation](https://github.com/postgres/postgres/blob/REL_16_15/src/backend/utils/adt/uuid.c) and [SQL Server uniqueidentifier reference](https://learn.microsoft.com/en-us/sql/t-sql/data-types/uniqueidentifier-transact-sql?view=sql-server-ver16).
- The earlier [EF Core and pgx pilot](../W002/EF_POSTGRES_LEFT_JOIN.md) ran on PostgreSQL 18.7 and supplied a comparison pattern. This issue uses the pinned [EF Core and Npgsql sources](../../upstream/lock.json) and a common PostgreSQL 16.15 fixture for the billing statements.

## Checks

The baseline fixture compiled against the prerequisite revision and failed where the typed left join, coalesce, SQL comparisons and UUID paging APIs were absent. Go unit tests check SQL generation, nullability, invalid inputs, parameter layout and bounded single-row reads.

| Scope | Result |
| --- | --- |
| Payment details on PostgreSQL 16.15 | Eight lookups matched across GoEF, EF Core/Npgsql and direct pgx on the same rows. The comparison covered all projected fields, both tariff branches, exact minor-unit amounts, nullable fields, scoped lookup and missing results. |
| Expired checkouts on PostgreSQL 16.15 | Six ordered pages matched across all three clients. The fixture covered all four status and time predicates, the strict cutoff boundary, absent and exclusive UUID cursors, page sizes, and the empty terminal page. |
| Command behavior | The GoEF trace checked exact binding values and order. The EF interceptor checked one server SQL command per input. EF bound one or two dynamic lookup parameters and two or three checkout page parameters including the limit and optional cursor. |
| Portable contract | Both billing cases passed on PostgreSQL 16.15/pgx v5.13.0, SQLite 3.54.1/modernc.org/sqlite v1.63.0, MySQL 8.4.13.1/go-sql-driver/mysql v1.10.0, and SQL Server 2022 CU28 Developer 16.0.4325.4/go-mssqldb v1.11.0. The SQL Server native-order control differed from the canonical order as expected. |

Go used version 1.27.4. The PostgreSQL Alpine image resolved to `sha256:aa6cb33cf4c19c765cefcf48d96176258800870a9a1e930ad126200f9d825139`. The reference client used .NET SDK 10.0.402, runtime 10.0.13, EF Core 10.0.15, and Npgsql EF Core provider and driver 10.0.4. Its [locked test project](../../../providers/postgres/testdata/ef_billing/README.md) compiles and executes LINQ through Npgsql. The comparison process receives the disposable fixture endpoint and uses the schema created and seeded by the Go test.

```powershell
dotnet restore providers/postgres/testdata/ef_billing/EfBilling.csproj --locked-mode --source https://api.nuget.org/v3/index.json
dotnet build providers/postgres/testdata/ef_billing/EfBilling.csproj -c Release --no-restore
python -B providers/postgres/testdata/portal_postgres.py --run '^TestPaymentBillingPostgres' --ef-dll providers/postgres/testdata/ef_billing/bin/Release/net10.0/EfBilling.dll
python -B test/conformance/lab/driver_run.py postgres --profile postgres-16.15 --production-adapters --relational-query --billing-queries
python -B test/conformance/lab/driver_run.py sqlite mysql sqlserver --production-adapters --relational-query --billing-queries --accept-sqlserver-eula
```

The documentation MCP probe passed at 12:22:58 UTC on 2026-12-03. Anonymous Firecrawl MCP 3.42.0 at `https://mcp.firecrawl.dev/v2/mcp` negotiated protocol `2025-06-18` and returned the official PostgreSQL 16.15 release, PostgreSQL 16 LIMIT and UUID documentation, SQL Server GUID ordering and binary-code-point collations, MySQL 8.4 binary casts, and SQLite BINARY collation. Exact PostgreSQL UUID comparison was corroborated in vendor source. [PostgreSQL LIMIT](https://www.postgresql.org/docs/16/queries-limit.html) | [SQL Server BIN2](https://learn.microsoft.com/en-us/sql/relational-databases/collations/collation-and-unicode-support?view=sql-server-ver16) | [MySQL binary cast](https://dev.mysql.com/doc/refman/8.4/en/cast-functions.html) | [SQLite BINARY](https://www.sqlite.org/datatype3.html#collation).

## Coverage and review

The production core covered 2,270 of 2,346 statements (96.76%). Queryable covered 385 of 400 (96.25%), and the dialect renderer covered 117 of 117. The provider statements reused from #41 are tied to identical source spans. The billing matrix additionally exercises the three methods of each provider's compiler, including the new feature declaration. The independent source review identified that existing custom compilers could otherwise ignore advanced SQL operations. GoEF now rejects such a query before compilation unless its compiler advertises the relevant features.
