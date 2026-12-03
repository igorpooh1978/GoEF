package postgres_test

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed testdata/billing_apply_schema.sql
var billingApplySchema string

const (
	billingApplyPaymentA = "018f4400-0000-7000-8000-000000000001"
	billingApplyPaymentB = "018f4400-0000-7000-8000-000000000002"
	billingApplyRefA     = "fixture-provider-a"
	billingApplyRefB     = "fixture-provider-b"
	billingApplyActor    = "018f4400-0000-7000-8000-000000000003"
)

var (
	billingApplyNow   = time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	billingApplyUntil = time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC)
	billingApplyEnd   = time.Date(2026, 2, 28, 10, 0, 0, 0, time.UTC)
)

type billingApplyFixture struct {
	portalFixture
	pool  *pgxpool.Pool
	trace *portalTracer
}

func TestBillingApplyNativeCharacterization(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	fixture := openBillingApplyFixture(t, ctx)
	const existing = "018f4400-0000-7000-8000-000000000004"
	const duplicate = "018f4400-0000-7000-8000-000000000005"
	key := billingApplyDedupeKey(billingApplyPaymentA)
	for _, id := range []string{existing, duplicate} {
		portalExec(t, ctx, fixture.observer, portalOutboxSQL, id, portalTeamA, portalProviderA, billingApplyPaymentA, key, billingApplyNow)
	}
	state := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	if state.PaymentStatus != "Pending" || state.AppliedAt != nil || len(state.Outbox) != 1 || state.Outbox[0].ID != existing {
		t.Fatal("native outbox dedupe did not independently preserve the original notification")
	}
	portalExec(t, ctx, fixture.observer, `ALTER TABLE notification_outbox ADD CONSTRAINT fixture_reject_outbox CHECK ("Attempts" > 0) NOT VALID`)
	err := pgx.BeginFunc(ctx, fixture.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, portalExtendSQL, portalSubA, billingApplyEnd, billingApplyNow); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, portalOutboxSQL, duplicate, portalTeamA, portalProviderA, billingApplyPaymentB,
			billingApplyDedupeKey(billingApplyPaymentB), billingApplyNow)
		return err
	})
	var pgErr *pgconn.PgError
	after := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentB)
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || after.Status != "Trial" ||
		!after.Until.Equal(billingApplyUntil) || len(after.Outbox) != 0 {
		t.Fatal("native outbox check did not roll back an earlier subscription update")
	}
}

func openBillingApplyFixture(t *testing.T, ctx context.Context) billingApplyFixture {
	t.Helper()
	fixture := openPortalFixture(t, ctx)
	portalExec(t, ctx, fixture.observer, billingPaymentSchema)
	portalExec(t, ctx, fixture.observer, billingApplySchema)
	portalExec(t, ctx, fixture.observer, `UPDATE teams SET "Name"=$2 WHERE "Id"=$1`, portalTeamA, "Settlement team")
	portalExec(t, ctx, fixture.observer, `UPDATE subscription_plans SET "ProviderPackage"='MaxTelegram'
		WHERE "Id"=(SELECT "PlanId" FROM team_subscriptions WHERE "Id"=$1)`, portalSubA)
	portalExec(t, ctx, fixture.observer, `UPDATE team_subscriptions SET "ValidUntil"=$2,"UpdatedAt"=$3 WHERE "Id"=$1`,
		portalSubA, billingApplyUntil, billingApplyNow.Add(-time.Hour))
	portalExec(t, ctx, fixture.observer, `INSERT INTO billing_payments
		("Id","TeamId","TariffCode","PeriodMonths","AmountMinor","Currency","ProviderPaymentId","Status","CreatedByUserId","CreatedAt")
		VALUES ($1,$2,'month',1,$3,'RUB',$4,'Pending',$5,$6), ($7,$2,'month',1,$3,'RUB',$8,'Pending',$5,$6)`,
		billingApplyPaymentA, portalTeamA, portalExactPrice, billingApplyRefA, billingApplyActor, billingApplyNow.Add(-time.Hour),
		billingApplyPaymentB, billingApplyRefB)

	trace := new(portalTracer)
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal("could not configure the settlement pool")
	}
	config.ConnConfig = fixture.config.Copy()
	config.ConnConfig.Tracer = trace
	config.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("could not open the settlement pool")
	}
	t.Cleanup(pool.Close)
	return billingApplyFixture{portalFixture: fixture, pool: pool, trace: trace}
}

func billingApplyDedupeKey(paymentID string) string {
	return "billing:" + strings.ReplaceAll(portalTeamA, "-", "") + ":paid:" + strings.ReplaceAll(paymentID, "-", "")
}

type billingApplyState struct {
	Status, BillingMode, RenewalMode string
	Until, UpdatedAt                 time.Time
	PaymentStatus                    string
	AppliedAt, PeriodFrom, PeriodTo  *time.Time
	RRN                              *string
	Renewals, Audits                 int
	Outbox                           []billingApplyOutboxRow
}

type billingApplyOutboxRow struct {
	ID, TargetID, Provider, Kind, Key, Status string
	Title, Body                               string
	Button                                    *string
	CreatedAt                                 time.Time
	Attempts                                  int
}

func readBillingApplyState(t *testing.T, ctx context.Context, conn *pgx.Conn, paymentID string) billingApplyState {
	t.Helper()
	var state billingApplyState
	const summary = `SELECT s."Status", s."BillingMode", s."RenewalMode", s."ValidUntil", s."UpdatedAt",
		p."Status", p."AppliedAt", p."AppliedPeriodFrom", p."AppliedPeriodTo", p."Rrn",
		(SELECT count(*) FROM subscription_renewals WHERE "SubscriptionId"=s."Id"),
		(SELECT count(*) FROM audit_log WHERE "TeamId"=s."TeamId" AND "EntityId"=s."Id")
		FROM team_subscriptions s JOIN billing_payments p ON p."TeamId"=s."TeamId"
		WHERE s."Id"=$1 AND p."Id"=$2`
	err := conn.QueryRow(ctx, summary, portalSubA, paymentID).Scan(&state.Status, &state.BillingMode, &state.RenewalMode,
		&state.Until, &state.UpdatedAt, &state.PaymentStatus, &state.AppliedAt, &state.PeriodFrom, &state.PeriodTo, &state.RRN,
		&state.Renewals, &state.Audits)
	if err != nil {
		t.Fatalf("read subscription settlement state (%T)", err)
	}
	rows, err := conn.Query(ctx, `SELECT "Id"::text,"ProviderConnectionId"::text,"Provider","Kind","DedupeKey","Status",
		"Title","Body","ButtonText","CreatedAt","Attempts" FROM notification_outbox
		WHERE "TeamId"=$1 AND "AggregateId"=$2 ORDER BY "ProviderConnectionId"`, portalTeamA, paymentID)
	if err != nil {
		t.Fatalf("read subscription notification outbox (%T)", err)
	}
	state.Outbox, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingApplyOutboxRow, error) {
		var result billingApplyOutboxRow
		err := row.Scan(&result.ID, &result.TargetID, &result.Provider, &result.Kind, &result.Key, &result.Status,
			&result.Title, &result.Body, &result.Button, &result.CreatedAt, &result.Attempts)
		return result, err
	})
	if err != nil {
		t.Fatalf("decode subscription notification outbox (%T)", err)
	}
	return state
}

func assertBillingApplyRecords(t *testing.T, ctx context.Context, conn *pgx.Conn, now, periodFrom, periodTo time.Time) {
	t.Helper()
	var renewalID, actor, source string
	var from, to, createdAt time.Time
	err := conn.QueryRow(ctx, `SELECT "Id"::text,"ActorUserId"::text,"Source","PeriodFrom","PeriodTo","CreatedAt"
		FROM subscription_renewals WHERE "SubscriptionId"=$1`, portalSubA).Scan(&renewalID, &actor, &source, &from, &to, &createdAt)
	if err != nil || actor != billingApplyActor || source != "PaymentFuture" || !from.Equal(periodFrom) || !to.Equal(periodTo) || !createdAt.Equal(now) {
		t.Fatalf("durable renewal does not capture the purchased period, actor and source (%T)", err)
	}
	if id := mustPortalUUID(t, renewalID); id[6]>>4 != 7 {
		t.Fatal("renewal ID is not a UUIDv7")
	}
	var auditID, entityType, action string
	var details []byte
	var timestamp time.Time
	err = conn.QueryRow(ctx, `SELECT "Id"::text,"ActorUserId"::text,"EntityType","Action","Timestamp","DetailsJson"
		FROM audit_log WHERE "TeamId"=$1 AND "EntityId"=$2`, portalTeamA, portalSubA).Scan(&auditID, &actor, &entityType, &action, &timestamp, &details)
	if err != nil || actor != billingApplyActor || action != "TEAM_SUBSCRIPTION_EXTENDED" || entityType != "TeamSubscription" || !timestamp.Equal(now) {
		t.Fatalf("durable audit does not capture the subscription, actor and action (%T)", err)
	}
	if id := mustPortalUUID(t, auditID); id[6]>>4 != 7 {
		t.Fatal("audit ID is not a UUIDv7")
	}
	var payload struct {
		Until  time.Time `json:"until"`
		Tariff string    `json:"tariff"`
		Months int       `json:"months"`
		Source string    `json:"source"`
	}
	if err := json.Unmarshal(details, &payload); err != nil || !payload.Until.Equal(periodTo) ||
		payload.Tariff != "month" || payload.Months != 1 || payload.Source != "PaymentFuture" {
		t.Fatal("durable audit JSONB does not capture the resulting expiry and purchased tariff")
	}
}
