# EF Core billing comparison

This console program is the EF Core reference for [GoEF #42](https://github.com/igorpooh1978/GoEF/issues/42). It reads the synthetic PostgreSQL schema seeded by the Go integration fixture. It runs the payment lookup and expired checkout page through EF Core LINQ and captures each executed reader command. The trace contains SQL and parameter counts.

## Build

Run these commands from this directory. The project selects SDK 10.0.402 and runtime 10.0.13. The NuGet lock pins EF Core 10.0.15, the Npgsql EF Core provider 10.0.4, and the Npgsql driver 10.0.4.

```sh
dotnet restore --locked-mode
dotnet build -c Release --no-restore
```

With the locked packages already in a local feed, use `dotnet restore --locked-mode --source <feed> -p:NuGetAudit=false` for offline restore. The output is `bin/Release/net10.0/EfBilling.dll`. Set `GOEF_BILLING_EF_DLL` to its absolute path for the Go comparison.

## Protocol

The process receives a schema name as its only argument. It reads `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD` and `PGDATABASE` from the fixture environment and accepts one JSON request on standard input.

```json
{
  "payments": [{"providerId": "fixture-payment"}],
  "checkouts": [{"cutoff": "2026-01-02T00:00:00Z", "after": null, "limit": 2}]
}
```

A payment lookup takes a provider ID, a payment ID, or a team ID with a payment ID. The response has ordered `payments`, `checkouts` and `commands` arrays. A missing payment is JSON null. Each command has `sql` and `parameterCount`. The process returns a nonzero exit status and a redacted diagnostic on failure.
