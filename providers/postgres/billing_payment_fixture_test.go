package postgres_test

import (
	"context"
	_ "embed"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/igorpooh1978/GoEF/model"
)

//go:embed testdata/billing_payment_schema.sql
var billingPaymentSchema string

const (
	billingFirstID       = "018f2000-0000-7000-8000-0000000000fe"
	billingSecondID      = "018f2000-0000-7000-8000-0000000000ff"
	billingThirdID       = "018f2000-0000-7000-8000-000000000100"
	billingFourthID      = "018f2000-0000-7000-8000-000000000200"
	billingSettledID     = "018f2000-0000-7000-8000-000000000101"
	billingBoundaryID    = "018f2000-0000-7000-8000-000000000202"
	billingFutureID      = "018f2000-0000-7000-8000-000000000203"
	billingUnknownID     = "018f2000-0000-7000-8000-000000000999"
	billingKnownProvider = "provider-first"
	billingNullProvider  = "provider-second"
	billingSettledRef    = "provider-settled"
)

var billingCutoff = portalBefore.Add(time.Hour)

// Native references from billing/repository/queries.go at
// 48c1ef78c31afed6505744b6f1ff3207c67d0f0a, without the caller's row locks.
const (
	billingNativePayment = `SELECT p."Id"::text,p."TeamId"::text,p."CreatedByUserId"::text,p."TariffCode",
COALESCE(t."Title",p."TariffCode"),team."Name",p."ProviderPaymentId",p."Status",p."Currency",
p."AmountMinor",p."PeriodMonths",p."ConfirmationUrl",p."Rrn",p."CreatedAt",p."AppliedAt",p."RefundedAt",
p."AppliedPeriodFrom",p."AppliedPeriodTo"
FROM billing_payments p JOIN teams team ON team."Id"=p."TeamId" LEFT JOIN billing_tariffs t ON t."Code"=p."TariffCode" `
	billingNativeCheckouts = `SELECT p."Id"::text,p."ProviderPaymentId" FROM billing_payments p
JOIN team_subscriptions s ON s."TeamId"=p."TeamId"
WHERE s."Status"='Trial' AND s."BillingMode"<>'Complimentary' AND s."ValidUntil"<$1
AND p."Status"='Pending' AND (NULLIF($2,'') IS NULL OR p."Id">NULLIF($2,'')::uuid)
ORDER BY p."Id" LIMIT $3`
)

type billingPaymentSnapshot struct {
	ID                model.UUID `json:"id"`
	TeamID            model.UUID `json:"teamId"`
	ActorID           model.UUID `json:"actorId"`
	TariffCode        string     `json:"tariffCode"`
	TariffTitle       string     `json:"tariffTitle"`
	TeamName          string     `json:"teamName"`
	ProviderID        string     `json:"providerId"`
	Status            string     `json:"status"`
	Currency          string     `json:"currency"`
	AmountMinor       int64      `json:"amountMinor"`
	PeriodMonths      int32      `json:"periodMonths"`
	ConfirmationURL   *string    `json:"confirmationUrl"`
	RRN               *string    `json:"rrn"`
	CreatedAt         time.Time  `json:"createdAt"`
	AppliedAt         *time.Time `json:"appliedAt"`
	RefundedAt        *time.Time `json:"refundedAt"`
	AppliedPeriodFrom *time.Time `json:"appliedPeriodFrom"`
	AppliedPeriodTo   *time.Time `json:"appliedPeriodTo"`
}

type billingCheckoutSnapshot struct {
	ID         model.UUID `json:"id"`
	ProviderID string     `json:"providerId"`
}

type billingPaymentLookup struct {
	ID         string `json:"id,omitempty"`
	TeamID     string `json:"teamId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
}

type billingCheckoutPage struct {
	Cutoff time.Time `json:"cutoff"`
	After  *string   `json:"after"`
	Limit  int       `json:"limit"`
}

type billingReferenceInput struct {
	Payments  []billingPaymentLookup `json:"payments"`
	Checkouts []billingCheckoutPage  `json:"checkouts"`
}

func openBillingPaymentFixture(t *testing.T, ctx context.Context) portalFixture {
	t.Helper()
	fixture := openPortalFixture(t, ctx)
	conn := fixture.observer
	portalExec(t, ctx, conn, billingPaymentSchema)
	portalExec(t, ctx, conn, `UPDATE teams SET "Name"=$2 WHERE "Id"=$1`, portalTeamA, "First team")
	portalExec(t, ctx, conn, `UPDATE teams SET "Name"=$2 WHERE "Id"=$1`, portalTeamB, "Second team")

	const planID = "018f1000-0000-7000-8000-000000000031"
	const complimentaryTeam = "018f2000-0000-7000-8000-000000000013"
	const activeTeam = "018f2000-0000-7000-8000-000000000014"
	const cutoffTeam = "018f2000-0000-7000-8000-000000000015"
	const futureTeam = "018f2000-0000-7000-8000-000000000016"
	const noSubscriptionTeam = "018f2000-0000-7000-8000-000000000017"
	for _, subscription := range []struct {
		team, id, status, mode string
		until                  time.Time
	}{
		{complimentaryTeam, "018f2000-0000-7000-8000-000000000023", "Trial", "Complimentary", portalBefore},
		{activeTeam, "018f2000-0000-7000-8000-000000000024", "Active", "Paid", portalBefore},
		{cutoffTeam, "018f2000-0000-7000-8000-000000000025", "Trial", "Trial", billingCutoff},
		{futureTeam, "018f2000-0000-7000-8000-000000000026", "Trial", "Trial", billingCutoff.Add(time.Second)},
		{noSubscriptionTeam, "", "", "", time.Time{}},
	} {
		portalExec(t, ctx, conn, `INSERT INTO teams ("Id") VALUES ($1)`, subscription.team)
		if subscription.id != "" {
			portalExec(t, ctx, conn, `INSERT INTO team_subscriptions
				("Id","TeamId","PlanId","Status","BillingMode","RenewalMode","ValidUntil","UpdatedAt")
				VALUES ($1,$2,$3,$4,$5,'Manual',$6,$7)`,
				subscription.id, subscription.team, planID, subscription.status, subscription.mode, subscription.until, portalBefore)
		}
	}
	const actorID = "8ab85b4e-7dc5-4ba1-a5ae-35b3f62a71bc"
	const insert = `INSERT INTO billing_payments
		("Id","TeamId","TariffCode","PeriodMonths","AmountMinor","Currency","ProviderPaymentId","Status","CreatedByUserId","CreatedAt")
		VALUES ($1,$2,$3,$4,$5,'RUB',$6,$7,$8,$9)`
	for _, payment := range []struct{ id, team, tariff, provider, status string }{
		{billingFourthID, portalTeamB, "month", "provider-fourth", "Pending"},
		{billingFutureID, futureTeam, "month", "provider-future", "Pending"},
		{billingSettledID, portalTeamA, "month", billingSettledRef, "Refunded"},
		{billingThirdID, portalTeamA, "month", "provider-third", "Pending"},
		{billingBoundaryID, cutoffTeam, "month", "provider-boundary", "Pending"},
		{billingSecondID, portalTeamB, "legacy-tariff", billingNullProvider, "Pending"},
		{"018f2000-0000-7000-8000-000000000201", noSubscriptionTeam, "month", "provider-unsubscribed", "Pending"},
		{"018f2000-0000-7000-8000-000000000103", activeTeam, "month", "provider-active", "Pending"},
		{"018f2000-0000-7000-8000-000000000102", complimentaryTeam, "month", "provider-complimentary", "Pending"},
		{billingFirstID, portalTeamA, "month", billingKnownProvider, "Pending"},
	} {
		portalExec(t, ctx, conn, insert, payment.id, payment.team, payment.tariff, 1, portalExactPrice,
			payment.provider, payment.status, actorID, portalBefore.Add(123456*time.Microsecond))
	}
	portalExec(t, ctx, conn, `UPDATE billing_payments SET "ConfirmationUrl"=$2 WHERE "Id"=$1`, billingFirstID, "https://checkout.example.invalid/first")
	portalExec(t, ctx, conn, `UPDATE billing_payments SET "ConfirmationUrl"=$2,"Rrn"=$3,"AppliedAt"=$4,
		"RefundedAt"=$5,"AppliedPeriodFrom"=$6,"AppliedPeriodTo"=$7 WHERE "Id"=$1`, billingSettledID, "", "REF-000012",
		portalBefore.Add(time.Minute), portalBefore.Add(time.Hour), portalBefore, portalBefore.AddDate(0, 1, 0))
	return fixture
}

func nativeBillingPayment(t *testing.T, ctx context.Context, conn *pgx.Conn, lookup billingPaymentLookup) *billingPaymentSnapshot {
	t.Helper()
	var row pgx.Row
	switch {
	case lookup.TeamID != "":
		row = conn.QueryRow(ctx, billingNativePayment+`WHERE p."TeamId"=$1 AND p."Id"=$2`, lookup.TeamID, lookup.ID)
	case lookup.ProviderID != "":
		row = conn.QueryRow(ctx, billingNativePayment+`WHERE p."ProviderPaymentId"=$1`, lookup.ProviderID)
	default:
		row = conn.QueryRow(ctx, billingNativePayment+`WHERE p."Id"=$1`, lookup.ID)
	}
	var payment billingPaymentSnapshot
	var id, team, actor string
	err := row.Scan(&id, &team, &actor, &payment.TariffCode, &payment.TariffTitle, &payment.TeamName, &payment.ProviderID,
		&payment.Status, &payment.Currency, &payment.AmountMinor, &payment.PeriodMonths, &payment.ConfirmationURL, &payment.RRN,
		&payment.CreatedAt, &payment.AppliedAt, &payment.RefundedAt, &payment.AppliedPeriodFrom, &payment.AppliedPeriodTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatalf("native payment projection failed (%T)", err)
	}
	payment.ID, payment.TeamID, payment.ActorID = mustPortalUUID(t, id), mustPortalUUID(t, team), mustPortalUUID(t, actor)
	return normalizeBillingPayment(&payment)
}

func nativeBillingCheckouts(t *testing.T, ctx context.Context, conn *pgx.Conn, page billingCheckoutPage) []billingCheckoutSnapshot {
	t.Helper()
	after := ""
	if page.After != nil {
		after = *page.After
	}
	rows, err := conn.Query(ctx, billingNativeCheckouts, page.Cutoff, after, page.Limit)
	if err != nil {
		t.Fatalf("native expired checkout query failed (%T)", err)
	}
	returnRows, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingCheckoutSnapshot, error) {
		var checkout billingCheckoutSnapshot
		var id string
		if err := row.Scan(&id, &checkout.ProviderID); err != nil {
			return checkout, err
		}
		checkout.ID, err = model.ParseUUID(id)
		return checkout, err
	})
	if err != nil {
		t.Fatalf("native expired checkout materialization failed (%T)", err)
	}
	return returnRows
}

func normalizeBillingPayment(payment *billingPaymentSnapshot) *billingPaymentSnapshot {
	if payment == nil {
		return nil
	}
	payment.CreatedAt = payment.CreatedAt.UTC()
	for _, instant := range []*time.Time{payment.AppliedAt, payment.RefundedAt, payment.AppliedPeriodFrom, payment.AppliedPeriodTo} {
		if instant != nil {
			*instant = instant.UTC()
		}
	}
	return payment
}

func TestPaymentBillingPostgresNativeBaseline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	fixture := openBillingPaymentFixture(t, ctx)
	first := nativeBillingPayment(t, ctx, fixture.observer, billingPaymentLookup{ID: billingFirstID, TeamID: portalTeamA})
	if first == nil || first.TeamName != "First team" || first.TariffTitle != "Monthly" || first.AmountMinor != portalExactPrice {
		t.Fatal("matched payment did not preserve the joined title, team or exact price")
	}
	missingTariff := nativeBillingPayment(t, ctx, fixture.observer, billingPaymentLookup{ProviderID: billingNullProvider})
	if missingTariff == nil || missingTariff.TariffTitle != "legacy-tariff" || missingTariff.ConfirmationURL != nil || missingTariff.AppliedAt != nil {
		t.Fatal("unmatched tariff fallback or payment nullability differed")
	}
	if nativeBillingPayment(t, ctx, fixture.observer, billingPaymentLookup{ID: billingFirstID, TeamID: portalTeamB}) != nil {
		t.Fatal("the native query returned the payment to another team")
	}
	for _, page := range billingCheckoutCases() {
		got := nativeBillingCheckouts(t, ctx, fixture.observer, page.input)
		assertBillingCheckoutIDs(t, got, page.ids)
	}
}

type billingCheckoutCase struct {
	name  string
	input billingCheckoutPage
	ids   []string
}

func billingCheckoutCases() []billingCheckoutCase {
	return []billingCheckoutCase{
		{"first", billingCheckoutPage{Cutoff: billingCutoff, Limit: 2}, []string{billingFirstID, billingSecondID}},
		{"next", billingCheckoutPage{Cutoff: billingCutoff, After: new(billingSecondID), Limit: 2}, []string{billingThirdID, billingFourthID}},
		{"end", billingCheckoutPage{Cutoff: billingCutoff, After: new(billingFourthID), Limit: 2}, []string{}},
		{"cutoff equality", billingCheckoutPage{Cutoff: portalBefore, Limit: 10}, []string{}},
		{"excluded cursor row", billingCheckoutPage{Cutoff: billingCutoff, After: new(billingSettledID), Limit: 1}, []string{billingFourthID}},
		{"later cutoff", billingCheckoutPage{Cutoff: billingCutoff.Add(2 * time.Second), Limit: 10},
			[]string{billingFirstID, billingSecondID, billingThirdID, billingFourthID, billingBoundaryID, billingFutureID}},
	}
}

func assertBillingCheckoutIDs(t *testing.T, got []billingCheckoutSnapshot, want []string) {
	t.Helper()
	ids := make([]string, len(got))
	for i, checkout := range got {
		ids[i] = checkout.ID.String()
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ordered checkout IDs differ: got %v, want %v", ids, want)
	}
}
