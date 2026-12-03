package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/providers/postgres"
	"github.com/igorpooh1978/GoEF/transaction"
)

const (
	billingApplyTeamLock = `SELECT 1 FROM teams team JOIN billing_payments p ON team."Id"=p."TeamId"
		WHERE p."ProviderPaymentId"=$1 FOR UPDATE OF team`
	billingApplyPaymentLock      = billingNativePayment + `WHERE p."ProviderPaymentId"=$1 FOR UPDATE OF p`
	billingApplySubscriptionLock = `SELECT s."Id",s."Status",s."ValidUntil",p."ProviderPackage"
		FROM team_subscriptions s JOIN subscription_plans p ON p."Id"=s."PlanId"
		WHERE s."TeamId"=$1 FOR UPDATE OF s`
	billingApplyRRN      = `UPDATE billing_payments SET "Rrn"=$2 WHERE "Id"=$1`
	billingApplyCancel   = `UPDATE billing_payments SET "Status"=$2 WHERE "Id"=$1`
	billingApplyMarkPaid = `UPDATE billing_payments SET "Status"='Succeeded',"AppliedAt"=$2,"Rrn"=$3,
		"AppliedPeriodFrom"=$4,"AppliedPeriodTo"=$5 WHERE "Id"=$1`
	billingApplyRenewal = `INSERT INTO subscription_renewals
		("Id","SubscriptionId","PeriodFrom","PeriodTo","Source","ActorUserId","CreatedAt")
		VALUES($1,$2,$3,$4,'PaymentFuture',$5,$6)
		ON CONFLICT ("SubscriptionId","PeriodFrom","PeriodTo") DO NOTHING`
	billingApplyTargets = `SELECT "Id","Provider" FROM provider_connections
		WHERE "TeamId"=$1 AND "State"='Active' AND "Purpose" IN ('Both','Notifications')
		AND NOT EXISTS(SELECT 1 FROM team_service_states WHERE "TeamId"=$1 AND "IsSuspended")
		AND ($2='MaxTelegram' OR "Provider"=$2)
		AND (("Provider"='Max' AND $3) OR ("Provider"='Telegram' AND $4))`
	billingApplyNotify = `INSERT INTO notification_outbox
		("Id","TeamId","ProviderConnectionId","Provider","Kind","AggregateId","DedupeKey","Title","Body","ButtonText","CreatedAt","Status","Attempts")
		VALUES($1,$2,$3,$4,'BillingPaymentSucceeded',$5,$6,'Оплата прошла',$7,$8,$9,'Pending',0)
		ON CONFLICT ("ProviderConnectionId","DedupeKey") DO NOTHING`
)

type billingApplySnapshot struct {
	ProviderID, Status, Currency string
	AmountMinor                  int64
	RRN                          *string
}

type billingApplyNotifications struct {
	MaxEnabled, TelegramEnabled bool
}

type billingApplyTariff struct {
	Code         string
	Title        string
	PeriodMonths int32
}

type billingApplyTarget struct {
	id       model.UUID
	provider string
}

type billingApplySubscription struct {
	id     model.UUID
	status string
	until  time.Time
	pack   string
}

// runBillingApply adapts the portal settlement sequence to a native GoEF
// transaction. The hook runs only after a new settlement's last write. Tests
// use it to synchronize a competing transaction before the first one commits.
func runBillingApply(ctx context.Context, f billingApplyFixture, snapshot billingApplySnapshot, notifications billingApplyNotifications, now time.Time, beforeCommit func(context.Context, *transaction.Tx) error) (err error) {
	tx, err := postgres.BeginTx(ctx, f.pool, sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tx.Close()) }()

	payment, err := lockBillingApplyPayment(ctx, tx, snapshot.ProviderID)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if payment.AmountMinor != snapshot.AmountMinor || payment.Currency != snapshot.Currency {
		return tx.Commit()
	}
	if payment.AppliedAt != nil {
		if billingApplyBlank(payment.RRN) && !billingApplyBlank(snapshot.RRN) {
			if _, err := tx.Exec(ctx, billingApplyRRN, payment.ID, snapshot.RRN); err != nil {
				return fmt.Errorf("backfill payment reference: %w", err)
			}
		}
		return tx.Commit()
	}
	switch snapshot.Status {
	case "Canceled":
		if _, err := tx.Exec(ctx, billingApplyCancel, payment.ID, snapshot.Status); err != nil {
			return fmt.Errorf("cancel payment: %w", err)
		}
		return tx.Commit()
	case "Succeeded":
	default:
		return tx.Commit()
	}

	compiler := postgres.Compiler{Schema: f.schema}
	tariff, err := readBillingApplyTariff(ctx, tx, compiler, payment.TariffCode)
	if err != nil {
		return err
	}
	subscription, err := lockBillingSubscription(ctx, tx, payment.TeamID)
	if err != nil {
		return err
	}
	from := subscription.until
	if now.After(from) {
		from = now
	}
	until := billingApplyAddMonths(from, tariff.PeriodMonths)
	targets, err := readBillingApplyTargets(ctx, tx, compiler.Descriptor(), payment.TeamID, subscription.pack, notifications)
	if err != nil {
		return fmt.Errorf("select billing notification destinations: %w", err)
	}
	if err := writeBillingSettlement(ctx, tx, payment, subscription.id, tariff, from, until, now, snapshot.RRN, targets); err != nil {
		return err
	}
	if beforeCommit != nil {
		if err := beforeCommit(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func lockBillingApplyPayment(ctx context.Context, tx *transaction.Tx, providerID string) (billingPaymentSnapshot, error) {
	return lockBillingPayment(ctx, tx, billingApplyTeamLock, billingApplyPaymentLock, providerID)
}

func lockBillingPayment(ctx context.Context, tx *transaction.Tx, teamSQL, paymentSQL string, key any) (billingPaymentSnapshot, error) {
	var payment billingPaymentSnapshot
	var locked int
	args := []any{key}
	if err := tx.Scan(ctx, teamSQL, args, &locked); err != nil {
		return payment, fmt.Errorf("lock team: %w", err)
	}
	err := tx.Scan(ctx, paymentSQL, args, &payment.ID, &payment.TeamID, &payment.ActorID,
		&payment.TariffCode, &payment.TariffTitle, &payment.TeamName, &payment.ProviderID, &payment.Status,
		&payment.Currency, &payment.AmountMinor, &payment.PeriodMonths, &payment.ConfirmationURL, &payment.RRN,
		&payment.CreatedAt, &payment.AppliedAt, &payment.RefundedAt, &payment.AppliedPeriodFrom, &payment.AppliedPeriodTo)
	if err != nil {
		return payment, fmt.Errorf("lock payment: %w", err)
	}
	return payment, nil
}

func lockBillingSubscription(ctx context.Context, tx *transaction.Tx, team model.UUID) (billingApplySubscription, error) {
	var subscription billingApplySubscription
	if err := tx.Scan(ctx, billingApplySubscriptionLock, []any{team},
		&subscription.id, &subscription.status, &subscription.until, &subscription.pack); err != nil {
		return subscription, fmt.Errorf("lock subscription: %w", err)
	}
	return subscription, nil
}

func readBillingApplyTariff(ctx context.Context, tx *transaction.Tx, compiler postgres.Compiler, code string) (billingApplyTariff, error) {
	var tariff billingApplyTariff
	mapped, err := model.Map(model.Struct[billingApplyTariff]("billing_tariffs", []string{"Code"}))
	if err != nil {
		return tariff, err
	}
	source := queryable.Table[billingApplyTariff](mapped.Entities()[0])
	key := queryable.Field[billingApplyTariff, string](source, "Code")
	title := queryable.Field[billingApplyTariff, string](source, "Title")
	months := queryable.Field[billingApplyTariff, int32](source, "PeriodMonths")
	read, err := queryable.Select[billingApplyTariff](compiler, queryable.From(source).Where(queryable.Equal(key, code)),
		queryable.Project(key, "Code"), queryable.Project(title, "Title"), queryable.Project(months, "PeriodMonths"))
	if err != nil {
		return tariff, err
	}
	tariff, found, err := read.FetchTx(ctx, tx)
	if err != nil {
		return tariff, fmt.Errorf("read billing tariff: %w", err)
	}
	if !found || tariff.PeriodMonths <= 0 {
		return tariff, errors.New("billing tariff cannot extend the subscription")
	}
	return tariff, nil
}

func readBillingApplyTargets(ctx context.Context, tx *transaction.Tx, dialect provider.Descriptor, team model.UUID, pack string, notifications billingApplyNotifications) ([]billingApplyTarget, error) {
	command := provider.Command{
		SQL: billingApplyTargets,
		Slots: []provider.Slot{{Kind: provider.KindUUID}, {Kind: provider.KindText},
			{Kind: provider.KindBoolean}, {Kind: provider.KindBoolean}},
		Columns: []provider.Column{{Kind: provider.KindUUID}, {Kind: provider.KindText}},
	}
	bindings := provider.Bindings{provider.UUID(team), provider.Text(pack),
		provider.Boolean(notifications.MaxEnabled), provider.Boolean(notifications.TelegramEnabled)}
	var targets []billingApplyTarget
	err := tx.ReadTransaction(ctx, dialect, command, bindings, func(rows provider.Rows) error {
		for {
			cells, err := rows.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			targets = append(targets, billingApplyTarget{model.UUID(cells[0].(provider.UUID)), string(cells[1].(provider.Text))})
		}
	})
	return targets, err
}

func writeBillingSettlement(ctx context.Context, tx *transaction.Tx, payment billingPaymentSnapshot, subscriptionID model.UUID,
	tariff billingApplyTariff, from, until, now time.Time, rrn *string, targets []billingApplyTarget,
) error {
	details, err := json.Marshal(struct {
		Until  time.Time `json:"until"`
		Tariff string    `json:"tariff"`
		Months int32     `json:"months"`
		Source string    `json:"source"`
	}{until, payment.TariffCode, tariff.PeriodMonths, "PaymentFuture"})
	if err != nil {
		return err
	}
	for _, write := range []struct {
		name, sql string
		args      []any
	}{
		{"extend subscription", portalExtendSQL, []any{subscriptionID, until, now}},
		{"record renewal", billingApplyRenewal, []any{model.UUID(uuid.NewV7()), subscriptionID, from, until, payment.ActorID, now}},
		{"record billing audit", portalAuditSQL, []any{model.UUID(uuid.NewV7()), payment.TeamID, subscriptionID, now, json.RawMessage(details), payment.ActorID}},
		{"mark payment applied", billingApplyMarkPaid, []any{payment.ID, now, rrn, from, until}},
	} {
		if _, err := tx.Exec(ctx, write.sql, write.args...); err != nil {
			return fmt.Errorf("%s: %w", write.name, err)
		}
	}

	key := "billing:" + strings.ReplaceAll(payment.TeamID.String(), "-", "") + ":paid:" + strings.ReplaceAll(payment.ID.String(), "-", "")
	days := int((until.Sub(now) + 24*time.Hour - 1) / (24 * time.Hour))
	body := fmt.Sprintf("Оплата прошла. Подписка «%s». До окончания осталось %d дн.", tariff.Title, days)
	for _, target := range targets {
		var button *string
		if target.provider == "Telegram" {
			button = new("Открыть приложение")
		}
		if _, err := tx.Exec(ctx, billingApplyNotify, model.UUID(uuid.NewV7()), payment.TeamID, target.id,
			target.provider, payment.ID, key, body, button, now); err != nil {
			return fmt.Errorf("queue billing notification: %w", err)
		}
	}
	return nil
}

func billingApplyBlank(value *string) bool {
	return value == nil || strings.TrimSpace(*value) == ""
}

func billingApplyAddMonths(value time.Time, months int32) time.Time {
	first := time.Date(value.Year(), value.Month()+time.Month(months), 1,
		value.Hour(), value.Minute(), value.Second(), value.Nanosecond(), value.Location())
	return first.AddDate(0, 0, min(value.Day(), first.AddDate(0, 1, -1).Day())-1)
}

func TestPortalBillingApply(t *testing.T) {
	t.Run("TX-PG-APPLY-001-S01", checkBillingApplyReplay)
	t.Run("TX-PG-APPLY-001-S02", checkBillingApplyConcurrentReplay)
	t.Run("TX-PG-APPLY-001-S03", checkBillingApplyLockOrder)
	t.Run("TX-PG-APPLY-001-S04", checkBillingApplyConflict)
	t.Run("TX-PG-APPLY-001-S05", checkBillingApplyRollback)
	t.Run("TX-PG-APPLY-001-S06", checkBillingApplyGuards)
	t.Run("TX-PG-APPLY-001-S07", checkBillingApplyConcurrentPayments)
	t.Run("TX-PG-APPLY-001-S08", checkBillingApplyRouting)
}
