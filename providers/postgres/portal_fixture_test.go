package postgres_test

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed testdata/portal_schema.sql
var portalSchema string

const (
	portalTeamA           = "018f1000-0000-7000-8000-000000000001"
	portalTeamB           = "018f1000-0000-7000-8000-000000000002"
	portalSubA            = "018f1000-0000-7000-8000-000000000011"
	portalSubB            = "018f1000-0000-7000-8000-000000000012"
	portalProviderA       = "018f1000-0000-7000-8000-000000000021"
	portalMissingProvider = "018f1000-0000-7000-8000-000000000022"
	portalAuditID         = "018f1000-0000-7000-8000-000000000051"
	portalOutboxID        = "018f1000-0000-7000-8000-000000000061"
	portalExactPrice      = int64(9007199254740993)
)

// The queries mirror selected projections and mutation steps from the portal's
// billing, teamadmin and platform repositories. See the fixture schema source.
const (
	portalTariffSQL = `SELECT "PriceMinor", "Currency" FROM billing_tariffs WHERE "Code" = $1`
	portalPlansSQL  = `SELECT "Code", "ProviderPackage", "MonthlyPriceMinor", "Currency"
		FROM subscription_plans WHERE "IsActive" = $1 ORDER BY "Code"`
	portalActivePlanSQL   = `SELECT "Id", "ProviderPackage" FROM subscription_plans WHERE "Code" = $1 AND "IsActive" = $2`
	portalSubscriptionSQL = `SELECT s."Id", s."Status", s."ValidUntil", p."ProviderPackage", p."Code"
		FROM team_subscriptions s JOIN subscription_plans p ON p."Id" = s."PlanId" WHERE s."TeamId" = $1`
	portalLockSQL = `SELECT s."Id" FROM team_subscriptions s JOIN subscription_plans p ON p."Id" = s."PlanId"
		WHERE s."TeamId" = $1 FOR UPDATE OF s`
	portalExtendSQL = `UPDATE team_subscriptions SET "Status" = 'Active', "BillingMode" = 'Paid', "RenewalMode" = 'Manual',
		"ValidUntil" = $2, "UpdatedAt" = $3 WHERE "Id" = $1`
	portalAuditSQL = `INSERT INTO audit_log ("Id", "TeamId", "EntityId", "EntityType", "Action", "Timestamp", "DetailsJson", "ActorUserId")
		VALUES ($1, $2, $3, 'TeamSubscription', 'TEAM_SUBSCRIPTION_EXTENDED', $4, $5, $6)`
	portalOutboxSQL = `INSERT INTO notification_outbox ("Id", "TeamId", "ProviderConnectionId", "Provider", "Kind", "AggregateId",
		"DedupeKey", "Title", "Body", "ButtonText", "CreatedAt", "Status", "Attempts")
		VALUES ($1, $2, $3, 'Telegram', 'BillingPaymentSucceeded', $4, $5, 'Payment received', 'Subscription extended', NULL, $6, 'Pending', 0)
		ON CONFLICT ("ProviderConnectionId", "DedupeKey") DO NOTHING`
)

var portalBefore = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

type portalFixture struct {
	observer *pgx.Conn
	config   *pgx.ConnConfig
	schema   string
}

func openPortalFixture(t *testing.T, ctx context.Context) portalFixture {
	t.Helper()
	marker := os.Getenv("GOEF_PORTAL_PG_FIXTURE")
	if marker == "" {
		t.Skip("run providers/postgres/testdata/portal_postgres.py for the isolated PostgreSQL 16.15 fixture")
	}
	const fixtureUser = "goef_portal_test"
	config, err := pgx.ParseConfig("")
	if err != nil || config.Host != "127.0.0.1" || config.User != fixtureUser || config.Database != fixtureUser || len(config.Fallbacks) != 0 {
		t.Fatal("invalid PostgreSQL portal fixture configuration")
	}
	observer, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal("could not connect to the isolated PostgreSQL portal observer")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := observer.Close(cleanup); err != nil {
			t.Error("could not close the portal observer")
		}
	})
	var version int
	var actualMarker string
	err = observer.QueryRow(ctx, `SELECT current_setting('server_version_num')::int, current_setting('goef.portal_fixture', true)`).Scan(&version, &actualMarker)
	if err != nil || version != 160015 || actualMarker != marker {
		t.Fatal("the portal observer did not match the isolated PostgreSQL 16.15 fixture")
	}

	schema := "portal_" + strings.ToLower(rand.Text())
	identifier := pgx.Identifier{schema}.Sanitize()
	portalExec(t, ctx, observer, "CREATE SCHEMA "+identifier)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := observer.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Error("could not drop the owned portal fixture schema")
		}
	})
	portalExec(t, ctx, observer, "SET search_path TO "+identifier)
	portalExec(t, ctx, observer, portalSchema)
	seedPortalFixture(t, ctx, observer)
	fixtureConfig := config.Copy()
	fixtureConfig.RuntimeParams["search_path"] = identifier
	return portalFixture{observer: observer, config: fixtureConfig, schema: schema}
}

func seedPortalFixture(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	const planA = "018f1000-0000-7000-8000-000000000031"
	const planB = "018f1000-0000-7000-8000-000000000032"
	portalExec(t, ctx, conn, `INSERT INTO teams ("Id") VALUES ($1), ($2)`, portalTeamA, portalTeamB)
	portalExec(t, ctx, conn, `INSERT INTO provider_connections ("Id", "TeamId") VALUES ($1, $2)`, portalProviderA, portalTeamA)
	portalExec(t, ctx, conn, `INSERT INTO billing_tariffs ("Id", "Code", "Title", "PriceMinor", "Currency", "PeriodMonths", "IsPublic", "SortOrder")
		VALUES ('018f1000-0000-7000-8000-000000000041', 'month', 'Monthly', $1, 'RUB', 1, true, 2),
		('018f1000-0000-7000-8000-000000000042', 'year', 'Annual', 120000, 'USD', 12, true, 1)`, portalExactPrice)
	portalExec(t, ctx, conn, `INSERT INTO subscription_plans ("Id", "Code", "ProviderPackage", "MonthlyPriceMinor", "Currency", "IsActive")
		VALUES ($1, 'zeta', 'Max', NULL, 'RUB', true),
		('018f1000-0000-7000-8000-000000000033', 'inactive', 'Telegram', 1, 'USD', false),
		($2, 'alpha', 'Telegram', $3, 'USD', true),
		('018f1000-0000-7000-8000-000000000034', 'free', 'MaxTelegram', 0, 'USD', true)`, planA, planB, portalExactPrice)
	portalExec(t, ctx, conn, `INSERT INTO team_subscriptions ("Id", "TeamId", "PlanId", "Status", "BillingMode", "RenewalMode", "ValidUntil", "UpdatedAt")
		VALUES ($1, $2, $3, 'Trial', 'Trial', 'Manual', $4, $4), ($5, $6, $7, 'Trial', 'Trial', 'Manual', $4, $4)`,
		portalSubA, portalTeamA, planA, portalBefore, portalSubB, portalTeamB, planB)
}

func portalExec(t *testing.T, ctx context.Context, conn *pgx.Conn, statement string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(ctx, statement, args...); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			t.Fatalf("portal fixture command failed (SQLSTATE %s)", pgErr.Code)
		}
		t.Fatalf("portal fixture command failed (%T)", err)
	}
}

func TestPortalPostgresNativeBaseline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	fixture := openPortalFixture(t, ctx)
	var price int64
	var currency string
	if err := fixture.observer.QueryRow(ctx, portalTariffSQL, "month").Scan(&price, &currency); err != nil || price != portalExactPrice || currency != "RUB" {
		t.Fatal("native tariff projection did not preserve the exact bigint amount")
	}
	writer, err := pgx.ConnectConfig(ctx, fixture.config)
	if err != nil {
		t.Fatal("could not open a native writer")
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = writer.Close(cleanup)
	})
	for _, example := range []struct {
		name, team, sub, provider string
		commit                    bool
	}{
		{"outbox foreign key rejection", portalTeamB, portalSubB, portalMissingProvider, false},
		{"commit", portalTeamA, portalSubA, portalProviderA, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			until := portalBefore.AddDate(0, 1, 0)
			err := pgx.BeginFunc(ctx, writer, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, portalExtendSQL, example.sub, until, portalBefore); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, portalAuditSQL, portalAuditID, example.team, example.sub, portalBefore, json.RawMessage(`{"source":"PaymentFuture"}`), nil); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, portalOutboxSQL, portalOutboxID, example.team, example.provider, example.sub, "baseline", portalBefore)
				return err
			})
			if example.commit && err != nil {
				t.Fatalf("native settlement failed (%T)", err)
			}
			if !example.commit {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
					t.Fatal("native outbox insert did not fail with SQLSTATE 23503")
				}
			}
			if !example.commit {
				until = portalBefore
			}
			assertPortalSettlement(t, ctx, fixture.observer, example.team, until, example.commit)
		})
	}
}

func assertPortalSettlement(t *testing.T, ctx context.Context, observer *pgx.Conn, team string, until time.Time, committed bool) {
	t.Helper()
	const state = `SELECT "Status", "ValidUntil",
		(SELECT count(*) FROM audit_log WHERE "TeamId" = $1),
		(SELECT count(*) FROM notification_outbox WHERE "TeamId" = $1)
		FROM team_subscriptions WHERE "TeamId" = $1`
	var status string
	var gotUntil time.Time
	var audit, outbox int
	if err := observer.QueryRow(ctx, state, team).Scan(&status, &gotUntil, &audit, &outbox); err != nil {
		t.Fatal("could not observe durable subscription, audit and outbox state")
	}
	wantStatus, wantCount := "Trial", 0
	if committed {
		wantStatus, wantCount = "Active", 1
	}
	if status != wantStatus || !gotUntil.Equal(until) || audit != wantCount || outbox != wantCount {
		t.Fatalf("observed settlement state status=%q until=%s audit=%d outbox=%d", status, gotUntil, audit, outbox)
	}
}
