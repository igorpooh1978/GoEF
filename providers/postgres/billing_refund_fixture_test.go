package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	billingRefundShortened = "TEAM_SUBSCRIPTION_SHORTENED"
	billingRefundUnknown   = "TEAM_SUBSCRIPTION_REFUND_PERIOD_UNKNOWN"
)

var billingRefundNow = billingApplyNow.AddDate(0, 0, 1)

type billingRefundState struct {
	billingApplyState
	RefundedAt *time.Time
}

type billingRefundAuditRow struct {
	ID, Action, EntityID, EntityType string
	ActorID                          *string
	At                               time.Time
	PaymentID                        string     `json:"paymentId"`
	Source                           string     `json:"source"`
	Months                           int        `json:"months"`
	Until                            time.Time  `json:"until"`
	PeriodFrom                       *time.Time `json:"periodFrom"`
	PeriodTo                         *time.Time `json:"periodTo"`
}

func settleBillingRefundFixture(t *testing.T, ctx context.Context, fixture billingApplyFixture, providerID string, now time.Time) {
	t.Helper()
	snapshot := applyFixtureSuccess()
	snapshot.ProviderID = providerID
	err := runBillingApply(ctx, fixture, snapshot, billingApplyNotifications{TelegramEnabled: true}, now, nil)
	if err != nil {
		t.Fatalf("could not seed a settled payment: %v", err)
	}
}

func readBillingRefundState(t *testing.T, ctx context.Context, conn *pgx.Conn, paymentID string) billingRefundState {
	t.Helper()
	state := billingRefundState{billingApplyState: readBillingApplyState(t, ctx, conn, paymentID)}
	if err := conn.QueryRow(ctx, `SELECT "RefundedAt" FROM billing_payments WHERE "Id"=$1`, paymentID).Scan(&state.RefundedAt); err != nil {
		t.Fatalf("could not read refund timestamp (%T)", err)
	}
	return state
}

func readBillingRefundAudits(t *testing.T, ctx context.Context, conn *pgx.Conn, paymentID string) []billingRefundAuditRow {
	t.Helper()
	const query = `SELECT "Id"::text,"Action","EntityId"::text,"EntityType","ActorUserId"::text,"Timestamp","DetailsJson"
		FROM audit_log WHERE "TeamId"=$1 AND "DetailsJson"->>'paymentId'=$2 ORDER BY "Id"`
	rows, err := conn.Query(ctx, query, portalTeamA, paymentID)
	if err != nil {
		t.Fatalf("could not query refund audit (%T)", err)
	}
	audits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (billingRefundAuditRow, error) {
		var result billingRefundAuditRow
		var payload []byte
		if err := row.Scan(&result.ID, &result.Action, &result.EntityID, &result.EntityType, &result.ActorID, &result.At, &payload); err != nil {
			return result, err
		}
		err := json.Unmarshal(payload, &result)
		return result, err
	})
	if err != nil {
		t.Fatalf("could not materialize refund audit (%T)", err)
	}
	return audits
}

func assertBillingRefundAudit(t *testing.T, ctx context.Context, conn *pgx.Conn, paymentID, action string, now, until time.Time) billingRefundAuditRow {
	t.Helper()
	audits := readBillingRefundAudits(t, ctx, conn, paymentID)
	if len(audits) != 1 {
		t.Fatalf("expected one refund audit, got %d", len(audits))
	}
	audit := audits[0]
	if audit.Action != action || audit.EntityID != portalSubA || audit.EntityType != "TeamSubscription" || audit.ActorID != nil ||
		audit.PaymentID != paymentID || audit.Source != "PaymentRefund" || audit.Months != 1 || !audit.At.Equal(now) || !audit.Until.Equal(until) {
		t.Fatalf("refund audit does not match the transaction: %+v", audit)
	}
	if id := mustPortalUUID(t, audit.ID); id[6]>>4 != 7 {
		t.Fatal("refund audit ID is not a UUIDv7")
	}
	return audit
}

func installBillingRefundAuditFailure(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	portalExec(t, ctx, conn, `ALTER TABLE audit_log ADD CONSTRAINT fixture_reject_refund_audit CHECK ("Action" <> 'TEAM_SUBSCRIPTION_SHORTENED')`)
}

func TestBillingRefundNativeCharacterization(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
	installBillingRefundAuditFailure(t, ctx, fixture.observer)
	before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	err := pgx.BeginFunc(ctx, fixture.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE billing_payments SET "Status"='Refunded',"RefundedAt"=$2 WHERE "Id"=$1`, billingApplyPaymentA, billingRefundNow)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE team_subscriptions SET "ValidUntil"=$2,"UpdatedAt"=$3 WHERE "Id"=$1`, portalSubA, billingApplyUntil, billingRefundNow)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_log ("Id","TeamId","EntityId","EntityType","Action","Timestamp","DetailsJson")
			VALUES ($1,$2,$3,'TeamSubscription',$4,$5,$6)`, portalAuditID, portalTeamA, portalSubA, billingRefundShortened, billingRefundNow, json.RawMessage(`{}`))
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("native refund audit was not rejected by the late check (%T)", err)
	}
	if after := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(before, after) {
		t.Fatal("native audit rejection did not roll back the refund marker and subscription update")
	}
}
