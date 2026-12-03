package postgres_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type billingRefundWorker struct {
	*billingApplyWorker
	result billingPaymentSnapshot
}

func startBillingRefundWorker(t *testing.T, ctx context.Context, run func(context.Context) (billingPaymentSnapshot, error)) *billingRefundWorker {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	worker := &billingRefundWorker{billingApplyWorker: &billingApplyWorker{done: make(chan struct{})}}
	t.Cleanup(func() {
		cancel()
		<-worker.done
	})
	go func() {
		defer close(worker.done)
		worker.result, worker.err = run(ctx)
	}()
	return worker
}

func startBillingRefundWebhook(t *testing.T, ctx context.Context, f billingApplyFixture, providerID string, now time.Time) *billingRefundWorker {
	t.Helper()
	return startBillingRefundWorker(t, ctx, func(ctx context.Context) (billingPaymentSnapshot, error) {
		err := runBillingApplyRefund(ctx, f, billingRefundSnapshot{
			ProviderID: providerID, Currency: "RUB", AmountMinor: portalExactPrice,
		}, now)
		return billingPaymentSnapshot{}, err
	})
}

func (w *billingRefundWorker) awaitRefund(t *testing.T, ctx context.Context, payment string, at time.Time) {
	t.Helper()
	w.await(t, ctx)
	if result := w.result; result.ID.String() != payment || result.Status != "Refunded" ||
		result.RefundedAt == nil || !result.RefundedAt.Equal(at) || result.AmountMinor != portalExactPrice {
		t.Fatal("the caller did not receive the exact refunded payment")
	}
}

func (w *billingRefundWorker) awaitAlreadyRefunded(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-w.done:
		if !errors.Is(w.err, errBillingRefundAlreadyRefunded) {
			t.Fatalf("the second caller did not observe the already-refunded result: %v", w.err)
		}
	case <-ctx.Done():
		t.Fatal("the second refund did not finish before the test deadline")
	}
}

type concurrentRefundPeriod struct {
	payment    string
	from, to   time.Time
	refundedAt time.Time
	until      time.Time
}

func checkBillingRefundConcurrent(t *testing.T) {
	t.Run("repeated manual refund", func(t *testing.T) {
		checkConcurrentManualRefund(t, billingApplyPaymentA, false)
	})
	t.Run("manual refund then webhook", func(t *testing.T) {
		checkConcurrentManualRefund(t, billingApplyPaymentA, true)
	})
	t.Run("parallel refund webhooks", checkConcurrentRefundWebhooks)
	t.Run("distinct payments on one team", func(t *testing.T) {
		checkConcurrentManualRefund(t, billingApplyPaymentB, false)
	})
}

func prepareConcurrentRefund(t *testing.T, ctx context.Context, f billingApplyFixture, distinct bool) time.Time {
	t.Helper()
	refs := []string{billingApplyRefA}
	if distinct {
		refs = append(refs, billingApplyRefB)
	}
	for _, ref := range refs {
		err := runBillingApply(ctx, f, billingApplySnapshot{
			ProviderID: ref, Status: "Succeeded", Currency: "RUB", AmountMinor: portalExactPrice,
		}, billingApplyNotifications{TelegramEnabled: true}, billingApplyNow, nil)
		if err != nil {
			t.Fatalf("could not settle the concurrent refund fixture: %v", err)
		}
	}
	if distinct {
		return time.Date(2026, time.March, 28, 10, 0, 0, 0, time.UTC)
	}
	return billingApplyEnd
}

func checkConcurrentManualRefund(t *testing.T, secondPayment string, secondIsWebhook bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	f := openBillingApplyFixture(t, ctx)
	distinct := secondPayment == billingApplyPaymentB
	originalExpiry := prepareConcurrentRefund(t, ctx, f, distinct)
	firstID := mustPortalUUID(t, billingApplyPaymentA)
	secondID := mustPortalUUID(t, secondPayment)
	firstTime := billingApplyNow.AddDate(0, 0, 5)
	secondTime := firstTime.Add(time.Hour)

	var sends atomic.Int32
	reached, release := make(chan struct{}), make(chan struct{})
	firstStart := f.trace.position()
	first := startBillingRefundWorker(t, ctx, func(ctx context.Context) (billingPaymentSnapshot, error) {
		return runBillingRefund(ctx, f, firstID, portalExactPrice, firstTime, func(payment billingPaymentSnapshot) error {
			if payment.ID != firstID || payment.Status != "Succeeded" || payment.AmountMinor != portalExactPrice || sends.Add(1) != 1 {
				return errors.New("unexpected first provider refund request")
			}
			close(reached)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})
	select {
	case <-reached:
	case <-first.done:
		t.Fatalf("the refund completed before it reached the provider sender: %v", first.err)
	case <-ctx.Done():
		t.Fatal("the refund did not reach the provider sender")
	}

	holder := concurrentRefundPID(t, f.trace, firstStart, billingRefundTeamLock)
	assertBillingRowLocked(t, ctx, f, billingProbeTeam, portalTeamA)
	assertBillingRowLocked(t, ctx, f, billingProbePayment, billingApplyPaymentA)
	assertBillingRowLocked(t, ctx, f, billingProbeSub, portalSubA)
	assertBillingLockSequence(t, f.trace, firstStart, holder, billingTeamLock, billingPaymentLock, billingSubscriptionLock)
	secondStart := f.trace.position()
	var second *billingRefundWorker
	teamLockSQL := billingRefundTeamLock
	if secondIsWebhook {
		second = startBillingRefundWebhook(t, ctx, f, billingApplyRefA, secondTime)
		teamLockSQL = billingApplyTeamLock
	} else {
		second = startBillingRefundWorker(t, ctx, func(ctx context.Context) (billingPaymentSnapshot, error) {
			return runBillingRefund(ctx, f, secondID, portalExactPrice, secondTime, func(payment billingPaymentSnapshot) error {
				if payment.ID != secondID || payment.Status != "Succeeded" || payment.AmountMinor != portalExactPrice || sends.Add(1) != 2 {
					return errors.New("unexpected second provider refund request")
				}
				return nil
			})
		})
	}
	waiter := expectBillingServerWait(t, ctx, f, secondStart, second.billingApplyWorker, teamLockSQL, holder)
	if sends.Load() != 1 {
		t.Fatal("the second provider refund request escaped the held team lock")
	}
	assertRefundsNotCommitted(t, ctx, f, originalExpiry, distinct)

	close(release)
	first.awaitRefund(t, ctx, billingApplyPaymentA, firstTime)
	events := []concurrentRefundPeriod{{
		payment: billingApplyPaymentA, from: billingApplyUntil, to: billingApplyEnd,
		refundedAt: firstTime, until: originalExpiry.Add(billingApplyUntil.Sub(billingApplyEnd)),
	}}
	wantSends := int32(1)
	switch {
	case distinct:
		second.awaitRefund(t, ctx, billingApplyPaymentB, secondTime)
		assertBillingLockSequence(t, f.trace, secondStart, waiter, billingTeamLock, billingPaymentLock, billingSubscriptionLock)
		events = append(events, concurrentRefundPeriod{
			payment: billingApplyPaymentB, from: billingApplyEnd, to: originalExpiry, refundedAt: secondTime,
			until: events[0].until.Add(billingApplyEnd.Sub(originalExpiry)),
		})
		wantSends = 2
	case secondIsWebhook:
		second.await(t, ctx)
		assertBillingLockSequence(t, f.trace, secondStart, waiter, billingTeamLock, billingPaymentLock)
	default:
		second.awaitAlreadyRefunded(t, ctx)
		assertBillingLockSequence(t, f.trace, secondStart, waiter, billingTeamLock, billingPaymentLock)
	}
	if got := sends.Load(); got != wantSends {
		t.Fatalf("provider refund request count does not match finalized payments: got %d, want %d", got, wantSends)
	}
	assertConcurrentRefundsCommitted(t, ctx, f, billingApplyUntil, events)
}

func checkConcurrentRefundWebhooks(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	f := openBillingApplyFixture(t, ctx)
	originalExpiry := prepareConcurrentRefund(t, ctx, f, false)
	// Block the first backend on the team row, then observe the second backend
	// queuing behind that waiter before allowing either refund to proceed.
	holder := holdBillingRow(t, ctx, f, billingProbeTeam, portalTeamA)
	firstTime := billingApplyNow.AddDate(0, 0, 5)
	firstStart := f.trace.position()
	first := startBillingRefundWebhook(t, ctx, f, billingApplyRefA, firstTime)
	firstPID := expectBillingServerWait(t, ctx, f, firstStart, first.billingApplyWorker, billingApplyTeamLock, holder.Conn().PgConn().PID())
	secondStart := f.trace.position()
	second := startBillingRefundWebhook(t, ctx, f, billingApplyRefA, firstTime.Add(time.Hour))
	secondPID := expectBillingServerWait(t, ctx, f, secondStart, second.billingApplyWorker, billingApplyTeamLock, firstPID)
	assertRefundsNotCommitted(t, ctx, f, originalExpiry, false)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal("could not release the team lock for queued provider refunds")
	}
	first.await(t, ctx)
	second.await(t, ctx)
	assertBillingLockSequence(t, f.trace, firstStart, firstPID, billingTeamLock, billingPaymentLock, billingSubscriptionLock)
	assertBillingLockSequence(t, f.trace, secondStart, secondPID, billingTeamLock, billingPaymentLock)
	assertConcurrentRefundsCommitted(t, ctx, f, billingApplyUntil, []concurrentRefundPeriod{{
		payment: billingApplyPaymentA, from: billingApplyUntil, to: billingApplyEnd, refundedAt: firstTime, until: billingApplyUntil,
	}})
}

func concurrentRefundPID(t *testing.T, trace *portalTracer, start int, teamLockSQL string) uint32 {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	for _, command := range trace.commands[start:] {
		if strings.Contains(command.sql, teamLockSQL) {
			return command.pid
		}
	}
	t.Fatal("the refund sender ran without a traced team lock")
	return 0
}

func assertRefundsNotCommitted(t *testing.T, ctx context.Context, f billingApplyFixture, expiry time.Time, distinct bool) {
	t.Helper()
	payments := []string{billingApplyPaymentA}
	if distinct {
		payments = append(payments, billingApplyPaymentB)
	}
	for _, id := range payments {
		state := readBillingApplyState(t, ctx, f.observer, id)
		if state.PaymentStatus != "Succeeded" || !state.Until.Equal(expiry) ||
			state.Renewals != len(payments) || state.Audits != len(payments) || len(state.Outbox) != 1 {
			t.Fatal("the independent observer saw refund effects before the contenders committed")
		}
	}
	assertRefundLedgerTotals(t, ctx, f, len(payments), 0)
}

func assertConcurrentRefundsCommitted(t *testing.T, ctx context.Context, f billingApplyFixture, expiry time.Time, events []concurrentRefundPeriod) {
	t.Helper()
	assertRefundLedgerTotals(t, ctx, f, len(events), len(events))
	for _, expected := range events {
		state := readBillingApplyState(t, ctx, f.observer, expected.payment)
		if state.PaymentStatus != "Refunded" || state.Status != "Active" || state.BillingMode != "Paid" ||
			state.RenewalMode != "Manual" || !state.Until.Equal(expiry) ||
			!state.UpdatedAt.Equal(events[len(events)-1].refundedAt) ||
			state.AppliedAt == nil || !state.AppliedAt.Equal(billingApplyNow) ||
			state.PeriodFrom == nil || !state.PeriodFrom.Equal(expected.from) ||
			state.PeriodTo == nil || !state.PeriodTo.Equal(expected.to) {
			t.Fatal("the independent observer did not see the exact final payment and subscription")
		}
		var refunded time.Time
		err := f.observer.QueryRow(ctx, "SELECT \"RefundedAt\" FROM billing_payments WHERE \"Id\" = $1", expected.payment).Scan(&refunded)
		if err != nil || !refunded.Equal(expected.refundedAt) {
			t.Fatalf("the refund marker was missing or overwritten after replay: %v", err)
		}
		assertSettlementEntries(t, ctx, f, billingSettlement{
			payment: expected.payment, begin: expected.from, end: expected.to,
		})
		assertConcurrentRefundAudit(t, ctx, f, expected)
	}
	if acquired := f.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("concurrent refunds left %d pool connections acquired", acquired)
	}
}

func assertRefundLedgerTotals(t *testing.T, ctx context.Context, f billingApplyFixture, settled, refunded int) {
	t.Helper()
	const statement = "SELECT (SELECT count(*) FROM subscription_renewals), (SELECT count(*) FROM notification_outbox), " +
		"(SELECT count(*) FROM audit_log), (SELECT count(*) FROM billing_payments WHERE \"Status\" = 'Refunded' OR \"RefundedAt\" IS NOT NULL)"
	var renewals, outbox, audits, payments int
	err := f.observer.QueryRow(ctx, statement).Scan(&renewals, &outbox, &audits, &payments)
	if err != nil || renewals != settled || outbox != settled || audits != settled+refunded || payments != refunded {
		t.Fatalf("refunds altered settlement history or did not finalize once: got renewals/outbox/audits/refunded %d/%d/%d/%d (%v)",
			renewals, outbox, audits, payments, err)
	}
}

func assertConcurrentRefundAudit(t *testing.T, ctx context.Context, f billingApplyFixture, expected concurrentRefundPeriod) {
	t.Helper()
	const statement = "SELECT count(*) FROM audit_log WHERE \"TeamId\" = $1 AND \"EntityId\" = $2 AND \"ActorUserId\" IS NULL " +
		"AND \"EntityType\" = 'TeamSubscription' AND \"Action\" = 'TEAM_SUBSCRIPTION_SHORTENED' AND \"Timestamp\" = $3 " +
		"AND \"DetailsJson\"->>'paymentId' = $4 AND \"DetailsJson\"->>'source' = 'PaymentRefund' AND \"DetailsJson\"->>'months' = '1' " +
		"AND (\"DetailsJson\"->>'periodFrom')::timestamptz = $5 AND (\"DetailsJson\"->>'periodTo')::timestamptz = $6 " +
		"AND (\"DetailsJson\"->>'until')::timestamptz = $7"
	var count int
	err := f.observer.QueryRow(ctx, statement, portalTeamA, portalSubA, expected.refundedAt,
		expected.payment, expected.from, expected.to, expected.until).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("the exact committed refund audit was missing or duplicated: got %d (%v)", count, err)
	}
}
