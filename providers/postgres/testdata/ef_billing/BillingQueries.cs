using Microsoft.EntityFrameworkCore;

sealed record PaymentRequest(Guid? TeamId = null, Guid? Id = null, string? ProviderId = null);

sealed record CheckoutRequest(DateTimeOffset Cutoff, int Limit, Guid? After = null);

sealed record PaymentResult(
    Guid Id,
    Guid TeamId,
    Guid ActorId,
    string TariffCode,
    string TariffTitle,
    string TeamName,
    string ProviderId,
    string Status,
    string Currency,
    long AmountMinor,
    int PeriodMonths,
    string? ConfirmationUrl,
    string? Rrn,
    DateTime CreatedAt,
    DateTime? AppliedAt,
    DateTime? RefundedAt,
    DateTime? AppliedPeriodFrom,
    DateTime? AppliedPeriodTo);

sealed record CheckoutResult(Guid Id, string ProviderId);

static class BillingQueries
{
    public static IQueryable<PaymentResult> Payment(BillingContext db, PaymentRequest request)
    {
        var payments = request switch
        {
            { TeamId: Guid teamId, Id: Guid id, ProviderId: null } =>
                db.Payments.Where(payment => payment.TeamId == teamId && payment.Id == id),
            { TeamId: null, Id: Guid id, ProviderId: null } =>
                db.Payments.Where(payment => payment.Id == id),
            { TeamId: null, Id: null, ProviderId: string providerId } =>
                db.Payments.Where(payment => payment.ProviderPaymentId == providerId),
            _ => throw new ArgumentException("Expected a single payment lookup shape.", nameof(request)),
        };

        return payments
            .Join(db.Teams, payment => payment.TeamId, team => team.Id, (payment, team) => new { payment, team })
            .LeftJoin(
                db.Tariffs,
                row => row.payment.TariffCode,
                tariff => tariff.Code,
                (row, tariff) => new PaymentResult(
                    row.payment.Id,
                    row.payment.TeamId,
                    row.payment.CreatedByUserId,
                    row.payment.TariffCode,
                    tariff!.Title ?? row.payment.TariffCode,
                    row.team.Name,
                    row.payment.ProviderPaymentId,
                    row.payment.Status,
                    row.payment.Currency,
                    row.payment.AmountMinor,
                    row.payment.PeriodMonths,
                    row.payment.ConfirmationUrl,
                    row.payment.Rrn,
                    row.payment.CreatedAt,
                    row.payment.AppliedAt,
                    row.payment.RefundedAt,
                    row.payment.AppliedPeriodFrom,
                    row.payment.AppliedPeriodTo));
    }

    public static IQueryable<CheckoutResult> Checkouts(BillingContext db, CheckoutRequest request)
    {
        var cutoff = request.Cutoff.UtcDateTime;
        var overdue = db.Subscriptions.Where(subscription =>
            subscription.Status == "Trial" &&
            subscription.BillingMode != "Complimentary" &&
            subscription.ValidUntil < cutoff);
        var pending = db.Payments.Where(payment => payment.Status == "Pending");
        if (request.After is Guid after)
        {
            pending = pending.Where(payment => payment.Id.CompareTo(after) > 0);
        }

        return pending
            .Join(overdue, payment => payment.TeamId, subscription => subscription.TeamId, (payment, _) => payment)
            .OrderBy(payment => payment.Id)
            .Take(request.Limit)
            .Select(payment => new CheckoutResult(payment.Id, payment.ProviderPaymentId));
    }
}
