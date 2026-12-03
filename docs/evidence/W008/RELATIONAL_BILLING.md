# Relational billing adoption



[GoEF issue #40](https://github.com/igorpooh1978/GoEF/issues/40). Baseline `5aaf0e6964c5f8fa66c959e76b951d3aff50bd4f`. Portal source inspected read-only at `83ed27d13051b782bf43919332225ee6bd0f1627`, using the billing, platform and team-admin repositories and the relevant columns and constraints in `backend/go/internal/schema/legacy.sql`. Test rows are synthetic.



## Upstream contracts



- EF Core 10.0.15 applies server predicates, adds the inner join, and binds projected columns on the relational select expression. SQL Server's Northwind test asserts a narrow server-side `INNER JOIN`, and SQLite's Northwind predicate tests assert bound parameters. GoEF uses typed direct-column comparisons and SQL collation, preserves an explicit detached result projection, and appends keys on each `OrderBy`. [EF Core relational translation](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/src/EFCore.Relational/Query/RelationalQueryableMethodTranslatingExpressionVisitor.cs#L870) · [Conjunctive predicates](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/src/EFCore.Relational/Query/SqlExpressions/SelectExpression.cs#L1728) · [SQL Server join evidence](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/test/EFCore.SqlServer.FunctionalTests/Query/NorthwindJoinQuerySqlServerTest.cs#L23) · [SQLite bound-predicate evidence](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/test/EFCore.Sqlite.FunctionalTests/Query/NorthwindWhereQuerySqliteTest.cs#L32)

- EF Core wraps caller-owned transactions and attaches the existing transaction to each relational command. GoEF uses the existing operation gate and physical connection for reads and writes, including participant ownership. [EF Core UseTransaction](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/src/EFCore.Relational/Storage/RelationalConnection.cs#L480) · [Command binding](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/src/EFCore.Relational/Storage/RelationalCommand.cs#L839) · [Transaction tests](https://github.com/dotnet/efcore/blob/b34c0e9d7e768aa808ded44f19e7f871bea6869f/test/EFCore.Relational.Specification.Tests/TransactionTestBase.cs#L154)

- Npgsql EF Core 10.0.4 maps GUIDs to native UUID and JSON documents to JSONB. Pomelo 9.0.0 maps GUID according to connector options and supports explicitly selected JSON storage. Its EF Core dependency is in the 9.x line. GoEF uses the documented per-provider representations with the pinned Go drivers. [Npgsql type source](https://github.com/npgsql/efcore.pg/blob/fe1109ecf52646ed6fc718a9a233353ef2e7baf9/src/EFCore.PG/Storage/Internal/NpgsqlTypeMappingSource.cs#L74) · [Npgsql JSON tests](https://github.com/npgsql/efcore.pg/blob/fe1109ecf52646ed6fc718a9a233353ef2e7baf9/test/EFCore.PG.FunctionalTests/Query/JsonDomQueryTest.cs#L24) · [Pomelo type source](https://github.com/PomeloFoundation/Pomelo.EntityFrameworkCore.MySql/blob/58dd6883cb9616fe49f671b943a826b459c0117f/src/EFCore.MySql/Storage/Internal/MySqlTypeMappingSource.cs#L133) · [pgx UUID and JSONB at v5.13.0](https://github.com/jackc/pgx/tree/v5.13.0/pgtype)

- Upstream source and tests were read as behavioral references under the [source lock](../../upstream/lock.json). The Go implementation and fixtures were authored independently. Running the upstream .NET suites is outside this Go differential run.



The PostgreSQL documentation MCP probe recorded `VERSION_MATCH_PASS` on 2026-12-03 at 09:48 UTC. The anonymous Streamable HTTP endpoint at `https://mcp.firecrawl.dev/v2/mcp` advertised `firecrawl-fastmcp` 3.42.0 and negotiated MCP `2025-06-18`. The `firecrawl_scrape` tool returned the exact official URLs, page status 200, the 16.15 release dated 2026-08-13, the 128-bit UUID type, JSON versus SQL NULL semantics, and the PostgreSQL 16 transaction tutorial. The first attempt recovered after a transient local DNS failure. Context7 initialized but did not resolve the guessed PostgreSQL 16 library ID. [PostgreSQL 16.15 release](https://www.postgresql.org/docs/16/release-16-15.html) · [UUID type](https://www.postgresql.org/docs/16/datatype-uuid.html) · [JSON types](https://www.postgresql.org/docs/16/datatype-json.html) · [Transactions](https://www.postgresql.org/docs/16/tutorial-transactions.html)



## Test results



| Test group | Result |

| --- | --- |

| Portal on PostgreSQL 16.15, pgx v5.13.0 | Seven Gherkin cases plus the independent pgx baseline passed twice on Go 1.27.4. The PostgreSQL image digest is `sha256:aa6cb33cf4c19c765cefcf48d96176258800870a9a1e930ad126200f9d825139`. |

| Four-provider relational suite | Three cases per provider passed on PostgreSQL 16.15 / pgx v5.13.0, SQLite 3.54.1 / modernc.org/sqlite v1.63.0, MySQL 8.4.13.1 / go-sql-driver/mysql v1.10.0, and SQL Server 2022 CU28 Developer 16.0.4325.4 / go-mssqldb v1.11.0. |

| Server dispatch and types | Captured a narrow projection, SQL conjunction, sort and join, and bind arguments separately. Checked UUIDv7, nullable prices, an exact integer above 2^53, and SQL NULL, JSON null and empty JSON containers. |

| Transaction recovery | Observed read-your-writes on the same connection, atomic commit of subscription, audit and outbox, then SQLSTATE 23503 from a real outbox foreign-key error and rollback of all writes. Borrowed pgx transactions remained caller-owned. |



```text

python -B providers/postgres/testdata/portal_postgres.py --count 2

python -B test/conformance/lab/driver_run.py postgres --profile postgres-16.15 --production-adapters --relational-query

python -B test/conformance/lab/driver_run.py sqlite mysql sqlserver --production-adapters --relational-query --accept-sqlserver-eula

python -B test/bootstrap/verify.py

```



The portable test was first compiled against the baseline. Its compile failure identified the missing relational API. The Portal native characterization passed on the same disposable image before exercising GoEF. The independent source review, Windows builds, vet and module test runs passed at production candidate `8ddd6ae9a0eb864864b37c67aff9944e24125759`. The external compile check selected both local GoEF modules and resolved pgx v5.13.0 from an application starting at v5.12.0. The final change also proves nullable UUID and JSONB with the same direct pgx oracle through a native read-only transaction.



## Statement coverage



Count each covered and total statement block once by source file and span. The core measurement selects all owned Go packages outside examples and merges the instrumented package runs. The provider totals combine the module unit tests and the matching instrumented live runs. The PostgreSQL total also includes the portal fixture, existing native transaction cases and the migration package on PostgreSQL 18.7.



| Owned module | Covered | Total | Coverage |

| --- | ---: | ---: | ---: |

| GoEF core | 2162 | 2239 | 96.56% |

| PostgreSQL | 258 | 269 | 95.91% |

| SQLite | 23 | 24 | 95.83% |

| MySQL | 25 | 26 | 96.15% |

| SQL Server | 32 | 32 | 100.00% |



A separate MCP probe at 09:52 UTC verified the SQLite 3.54.1, MySQL 8.4.13.1 and SQL Server CU28 release identities and SQL JOIN documentation on the same endpoint. [SQLite 3.54.1](https://www.sqlite.org/releaselog/3_54_1.html) · [MySQL 8.4.13.1](https://dev.mysql.com/doc/relnotes/mysql/8.4/en/news-8-4-13-1.html) · [SQL Server 2022 CU28](https://support.microsoft.com/en-us/servicing/sql/sql-server-2022/kb5023451-build-versions)
