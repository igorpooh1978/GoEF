using System.Data.Common;
using System.Text.Json;
using System.Text.Json.Serialization;
using Microsoft.EntityFrameworkCore;
using Microsoft.EntityFrameworkCore.Diagnostics;
using Npgsql;

var json = new JsonSerializerOptions(JsonSerializerDefaults.Web)
{
    RespectRequiredConstructorParameters = true,
    UnmappedMemberHandling = JsonUnmappedMemberHandling.Disallow,
};

if (args.Length != 1 || string.IsNullOrWhiteSpace(args[0]))
{
    Console.Error.WriteLine("Expected the disposable fixture schema name.");
    return 2;
}

using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(30));
try
{
    var request = await JsonSerializer.DeserializeAsync<Request>(Console.OpenStandardInput(), json, timeout.Token)
        ?? throw new JsonException();
    var connection = new NpgsqlConnectionStringBuilder
    {
        Host = RequiredEnvironment("PGHOST"),
        Port = int.Parse(RequiredEnvironment("PGPORT"), System.Globalization.CultureInfo.InvariantCulture),
        Username = RequiredEnvironment("PGUSER"),
        Password = RequiredEnvironment("PGPASSWORD"),
        Database = RequiredEnvironment("PGDATABASE"),
        Pooling = false,
        Timeout = 5,
        CommandTimeout = 10,
        IncludeErrorDetail = false,
    };
    var trace = new CommandTrace();
    var options = new DbContextOptionsBuilder<BillingContext>()
        .UseNpgsql(connection.ConnectionString, npgsql => npgsql.SetPostgresVersion(16, 15))
        .UseQueryTrackingBehavior(QueryTrackingBehavior.NoTracking)
        .AddInterceptors(trace)
        .Options;
    await using var db = new BillingContext(options, args[0]);
    var payments = new List<PaymentResult?>(request.Payments.Length);
    foreach (var lookup in request.Payments)
    {
        payments.Add(await BillingQueries.Payment(db, lookup).SingleOrDefaultAsync(timeout.Token));
    }

    var checkouts = new List<List<CheckoutResult>>(request.Checkouts.Length);
    foreach (var page in request.Checkouts)
    {
        checkouts.Add(await BillingQueries.Checkouts(db, page).ToListAsync(timeout.Token));
    }

    await JsonSerializer.SerializeAsync(
        Console.OpenStandardOutput(), new Response(payments, checkouts, trace.Commands), json, timeout.Token);
    return 0;
}
catch (PostgresException error)
{
    Console.Error.WriteLine($"EF billing PostgreSQL command failed (SQLSTATE {error.SqlState}).");
    return 1;
}
catch (Exception error)
{
    Console.Error.WriteLine($"EF billing fixture failed ({error.GetType().Name}).");
    return 1;
}

static string RequiredEnvironment(string name) =>
    Environment.GetEnvironmentVariable(name) ?? throw new InvalidOperationException();

sealed record Request(PaymentRequest[] Payments, CheckoutRequest[] Checkouts);

sealed record Response(
    List<PaymentResult?> Payments,
    List<List<CheckoutResult>> Checkouts,
    IReadOnlyList<CommandInfo> Commands);

sealed record CommandInfo(string Sql, int ParameterCount);

sealed class CommandTrace : DbCommandInterceptor
{
    private readonly List<CommandInfo> commands = [];

    public IReadOnlyList<CommandInfo> Commands => commands;

    public override ValueTask<InterceptionResult<DbDataReader>> ReaderExecutingAsync(
        DbCommand command,
        CommandEventData eventData,
        InterceptionResult<DbDataReader> result,
        CancellationToken cancellationToken = default)
    {
        commands.Add(new CommandInfo(command.CommandText, command.Parameters.Count));
        return ValueTask.FromResult(result);
    }
}
