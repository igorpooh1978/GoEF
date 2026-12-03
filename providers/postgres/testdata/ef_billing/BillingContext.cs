using Microsoft.EntityFrameworkCore;

sealed class BillingContext(DbContextOptions<BillingContext> options, string schema) : DbContext(options)
{
    public DbSet<BillingPayment> Payments => Set<BillingPayment>();
    public DbSet<BillingTariff> Tariffs => Set<BillingTariff>();
    public DbSet<Team> Teams => Set<Team>();
    public DbSet<TeamSubscription> Subscriptions => Set<TeamSubscription>();

    protected override void OnModelCreating(ModelBuilder models)
    {
        models.HasDefaultSchema(schema);
        models.Entity<BillingPayment>().ToTable("billing_payments");
        models.Entity<BillingTariff>().ToTable("billing_tariffs").HasKey(tariff => tariff.Code);
        models.Entity<Team>().ToTable("teams");
        models.Entity<TeamSubscription>().ToTable("team_subscriptions");
    }
}

sealed class BillingPayment
{
    public Guid Id { get; init; }
    public Guid TeamId { get; init; }
    public Guid CreatedByUserId { get; init; }
    public required string TariffCode { get; init; }
    public required string ProviderPaymentId { get; init; }
    public required string Status { get; init; }
    public required string Currency { get; init; }
    public long AmountMinor { get; init; }
    public int PeriodMonths { get; init; }
    public string? ConfirmationUrl { get; init; }
    public string? Rrn { get; init; }
    public DateTime CreatedAt { get; init; }
    public DateTime? AppliedAt { get; init; }
    public DateTime? RefundedAt { get; init; }
    public DateTime? AppliedPeriodFrom { get; init; }
    public DateTime? AppliedPeriodTo { get; init; }
}

sealed class BillingTariff
{
    public required string Code { get; init; }
    public required string Title { get; init; }
}

sealed class Team
{
    public Guid Id { get; init; }
    public required string Name { get; init; }
}

sealed class TeamSubscription
{
    public Guid Id { get; init; }
    public Guid TeamId { get; init; }
    public required string Status { get; init; }
    public required string BillingMode { get; init; }
    public DateTime ValidUntil { get; init; }
}
