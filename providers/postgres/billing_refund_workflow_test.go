package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
	"uuid"

	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/providers/postgres"
	"github.com/igorpooh1978/GoEF/transaction"
)

const (
	billingRefundTeamLock = `SELECT 1 FROM teams team JOIN billing_payments p ON team."Id"=p."TeamId"
		WHERE p."Id"=$1 FOR UPDATE OF team`
	billingRefundPaymentLock = billingNativePayment + `WHERE p."Id"=$1 FOR UPDATE OF p`
	billingRefundMark        = `UPDATE billing_payments SET "Status"='Refunded',"RefundedAt"=$2 WHERE "Id"=$1`
	billingRefundShorten     = `UPDATE team_subscriptions SET "Status"=$2,"ValidUntil"=$3,"UpdatedAt"=$4 WHERE "Id"=$1`
	billingRefundAudit       = `INSERT INTO audit_log ("Id","TeamId","EntityId","EntityType","Action","Timestamp","DetailsJson","ActorUserId")
		VALUES($1,$2,$3,'TeamSubscription',$4,$5,$6,NULL)`
	billingRefundHistoricalPeriod = `SELECT r."PeriodFrom",r."PeriodTo" FROM subscription_renewals r
		WHERE r."SubscriptionId"=$1 AND r."ActorUserId"=$2 AND r."CreatedAt"=$3 AND r."Source"='PaymentFuture'
		AND NOT EXISTS (
			SELECT 1 FROM billing_payments p WHERE p."TeamId"=$4 AND p."CreatedByUserId"=$2 AND p."AppliedAt"=$3 AND p."Id"<>$5
		)
		LIMIT 2`
)

var (
	errBillingRefundMissing         = errors.New("billing payment not found")
	errBillingRefundAlreadyRefunded = errors.New("billing payment already refunded")
	errBillingRefundNotRefundable   = errors.New("billing payment is not settled")
	errBillingRefundAmount          = errors.New("billing refund amount does not match the payment")
	errBillingRefundUnsettled       = errors.New("refunded payment has not settled locally")
)

type billingRefundSnapshot struct {
	ProviderID, Currency string
	AmountMinor          int64
}

type billingRefundPeriod struct {
	from, to time.Time
}

type billingRefundDetails struct {
	PaymentID  string     `json:"paymentId"`
	Source     string     `json:"source"`
	Until      time.Time  `json:"until"`
	Months     int32      `json:"months"`
	PeriodFrom *time.Time `json:"periodFrom,omitempty"`
	PeriodTo   *time.Time `json:"periodTo,omitempty"`
}

// These adapters reproduce the portal repository branches with GoEF transactions.
// The sender is a local test double and never issues a provider request.
func runBillingRefund(ctx context.Context, f billingApplyFixture, id model.UUID, amount int64,
	now time.Time, send func(billingPaymentSnapshot) error,
) (_ billingPaymentSnapshot, err error) {
	tx, err := postgres.BeginTx(ctx, f.pool, sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return billingPaymentSnapshot{}, err
	}
	defer func() { err = errors.Join(err, tx.Close()) }()

	payment, err := lockBillingPayment(ctx, tx, billingRefundTeamLock, billingRefundPaymentLock, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return billingPaymentSnapshot{}, errBillingRefundMissing
	case err != nil:
		return billingPaymentSnapshot{}, err
	case billingRefundRecorded(payment):
		return billingPaymentSnapshot{}, errBillingRefundAlreadyRefunded
	case payment.Status != "Succeeded" || payment.AppliedAt == nil:
		return billingPaymentSnapshot{}, errBillingRefundNotRefundable
	case payment.AmountMinor != amount:
		return billingPaymentSnapshot{}, errBillingRefundAmount
	}
	if err := recordBillingRefund(ctx, tx, f, payment, now, send); err != nil {
		return billingPaymentSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return billingPaymentSnapshot{}, err
	}
	payment.Status = "Refunded"
	payment.RefundedAt = &now
	return payment, nil
}

func runBillingApplyRefund(ctx context.Context, f billingApplyFixture, snapshot billingRefundSnapshot, now time.Time) (err error) {
	tx, err := postgres.BeginTx(ctx, f.pool, sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tx.Close()) }()

	payment, err := lockBillingApplyPayment(ctx, tx, snapshot.ProviderID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return tx.Commit()
	case err != nil:
		return err
	case snapshot.AmountMinor != payment.AmountMinor || snapshot.Currency != payment.Currency || billingRefundRecorded(payment):
		return tx.Commit()
	case payment.Status == "Pending":
		return errBillingRefundUnsettled
	case payment.Status != "Succeeded" || payment.AppliedAt == nil:
		return tx.Commit()
	}
	if err := recordBillingRefund(ctx, tx, f, payment, now, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func billingRefundRecorded(payment billingPaymentSnapshot) bool {
	return payment.Status == "Refunded" || payment.RefundedAt != nil
}

func recordBillingRefund(ctx context.Context, tx *transaction.Tx, f billingApplyFixture, payment billingPaymentSnapshot,
	now time.Time, send func(billingPaymentSnapshot) error,
) error {
	var subscription billingApplySubscription
	var details billingRefundDetails
	var payload json.RawMessage
	var auditID model.UUID
	var action, status string
	var credited bool
	if payment.PeriodMonths > 0 {
		var err error
		subscription, err = lockBillingSubscription(ctx, tx, payment.TeamID)
		if err != nil {
			return err
		}
		period, err := readBillingRefundPeriod(ctx, tx, postgres.Compiler{Schema: f.schema}, payment, subscription.id)
		if err != nil {
			return err
		}
		details = billingRefundDetails{
			PaymentID: payment.ID.String(), Source: "PaymentRefund", Until: subscription.until, Months: payment.PeriodMonths,
		}
		action = "TEAM_SUBSCRIPTION_REFUND_PERIOD_UNKNOWN"
		credited = period.to.After(period.from)
		if credited {
			// Remove the originally credited duration and retain later credits.
			// Calendar month arithmetic is not invertible.
			details.Until = subscription.until.Add(period.from.Sub(period.to))
			details.PeriodFrom, details.PeriodTo = &period.from, &period.to
			status = subscription.status
			if !now.Before(details.Until) {
				status = "Expired"
			}
			action = "TEAM_SUBSCRIPTION_SHORTENED"
		}
		payload, err = json.Marshal(details)
		if err != nil {
			return err
		}
		auditID = model.UUID(uuid.NewV7())
	}

	// The provider call is allowed only after local state and locks are checked.
	if send != nil {
		if err := send(payment); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, billingRefundMark, payment.ID, now); err != nil {
		return fmt.Errorf("record refund: %w", err)
	}
	if payment.PeriodMonths <= 0 {
		return nil
	}
	if credited {
		if _, err := tx.Exec(ctx, billingRefundShorten, subscription.id, status, details.Until, now); err != nil {
			return fmt.Errorf("shorten refunded subscription: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, billingRefundAudit, auditID, payment.TeamID, subscription.id, action, now, payload); err != nil {
		return fmt.Errorf("record refund audit: %w", err)
	}
	return nil
}

func readBillingRefundPeriod(ctx context.Context, tx *transaction.Tx, compiler postgres.Compiler,
	payment billingPaymentSnapshot, subscriptionID model.UUID,
) (billingRefundPeriod, error) {
	if payment.AppliedPeriodFrom != nil && payment.AppliedPeriodTo != nil {
		return billingRefundPeriod{from: *payment.AppliedPeriodFrom, to: *payment.AppliedPeriodTo}, nil
	}
	command := provider.Command{
		SQL: billingRefundHistoricalPeriod,
		Slots: []provider.Slot{{Kind: provider.KindUUID}, {Kind: provider.KindUUID}, {Kind: provider.KindTimestamp},
			{Kind: provider.KindUUID}, {Kind: provider.KindUUID}},
		Columns: []provider.Column{{Kind: provider.KindTimestamp}, {Kind: provider.KindTimestamp}},
	}
	bindings := provider.Bindings{provider.UUID(subscriptionID), provider.UUID(payment.ActorID), provider.Timestamp(*payment.AppliedAt),
		provider.UUID(payment.TeamID), provider.UUID(payment.ID)}
	var matches []billingRefundPeriod
	err := tx.ReadTransaction(ctx, compiler.Descriptor(), command, bindings, func(rows provider.Rows) error {
		for {
			cells, err := rows.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			matches = append(matches, billingRefundPeriod{
				from: time.Time(cells[0].(provider.Timestamp)),
				to:   time.Time(cells[1].(provider.Timestamp)),
			})
		}
	})
	if err != nil {
		return billingRefundPeriod{}, fmt.Errorf("read historical refund period: %w", err)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return billingRefundPeriod{}, nil
}

func TestPortalBillingRefund(t *testing.T) {
	t.Run("TX-PG-REFUND-001-S01", checkBillingRefundReplay)
	t.Run("TX-PG-REFUND-001-S02", checkBillingRefundConcurrent)
	t.Run("TX-PG-REFUND-001-S03", checkBillingRefundPeriods)
	t.Run("TX-PG-REFUND-001-S04", checkBillingRefundGuards)
	t.Run("TX-PG-REFUND-001-S05", checkBillingRefundRollback)
}
