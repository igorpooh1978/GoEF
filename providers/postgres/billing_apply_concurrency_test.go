package postgres_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/transaction"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	billingProbeTeam    = "SELECT \"Id\"::text FROM teams WHERE \"Id\" = $1 FOR UPDATE NOWAIT"
	billingProbePayment = "SELECT \"Id\"::text FROM billing_payments WHERE \"Id\" = $1 FOR UPDATE NOWAIT"
	billingProbeSub     = "SELECT \"Id\"::text FROM team_subscriptions WHERE \"Id\" = $1 FOR UPDATE NOWAIT"

	billingTeamLock         = "FOR UPDATE OF team"
	billingPaymentLock      = "FOR UPDATE OF p"
	billingSubscriptionLock = "FOR UPDATE OF s"
)

type billingApplyWorker struct {
	done chan struct{}
	err  error
}

func startBillingApplyWorker(t *testing.T, ctx context.Context, f billingApplyFixture, providerID string, rrn *string, beforeCommit func(context.Context, *transaction.Tx) error) *billingApplyWorker {
	t.Helper()
	workerCtx, cancel := context.WithCancel(ctx)
	worker := &billingApplyWorker{done: make(chan struct{})}
	t.Cleanup(func() {
		cancel()
		<-worker.done
	})
	go func() {
		defer close(worker.done)
		worker.err = runBillingApply(workerCtx, f, billingApplySnapshot{
			ProviderID: providerID, Status: "Succeeded", Currency: "RUB",
			AmountMinor: portalExactPrice, RRN: rrn,
		}, billingApplyNotifications{TelegramEnabled: true}, billingApplyNow, beforeCommit)
	}()
	return worker
}

func (w *billingApplyWorker) await(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-w.done:
		if w.err != nil {
			t.Fatalf("concurrent billing Apply failed: %v", w.err)
		}
	case <-ctx.Done():
		t.Fatal("billing Apply did not finish before the test deadline")
	}
}

func beginPausedBillingApply(t *testing.T, ctx context.Context, f billingApplyFixture, rrn *string) (*billingApplyWorker, uint32, func()) {
	t.Helper()
	ready := make(chan uint32, 1)
	release := make(chan struct{})
	worker := startBillingApplyWorker(t, ctx, f, billingApplyRefA, rrn, func(ctx context.Context, tx *transaction.Tx) error {
		var pid int32
		if err := tx.Scan(ctx, "SELECT pg_backend_pid()", nil, &pid); err != nil {
			return err
		}
		ready <- uint32(pid)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	select {
	case pid := <-ready:
		return worker, pid, func() { close(release) }
	case <-worker.done:
		t.Fatalf("billing Apply exited before the commit barrier: %v", worker.err)
	case <-ctx.Done():
		t.Fatal("billing Apply did not reach the commit barrier")
	}
	return nil, 0, nil
}

func checkBillingApplyConcurrentReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	f := openBillingApplyFixture(t, ctx)
	first, holderPID, release := beginPausedBillingApply(t, ctx, f, nil)
	assertBillingBeforeConcurrentCommit(t, ctx, f)
	start := f.trace.position()
	rrn := "received-on-replay"
	replay := startBillingApplyWorker(t, ctx, f, billingApplyRefA, &rrn, nil)
	waiterPID := expectBillingServerWait(t, ctx, f, start, replay, billingTeamLock, holderPID)
	release()
	first.await(t, ctx)
	replay.await(t, ctx)

	assertBillingLockSequence(t, f.trace, start, waiterPID, billingTeamLock, billingPaymentLock)
	assertBillingSettlement(t, ctx, f, billingApplyEnd, billingSettlement{
		payment: billingApplyPaymentA, begin: billingApplyUntil, end: billingApplyEnd, rrn: rrn,
	})
	assertBillingPending(t, ctx, f, billingApplyPaymentB)
}

func checkBillingApplyConcurrentPayments(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	f := openBillingApplyFixture(t, ctx)
	firstRRN, secondRRN := "receipt-for-A", "receipt-for-B"
	first, holderPID, release := beginPausedBillingApply(t, ctx, f, &firstRRN)
	assertBillingBeforeConcurrentCommit(t, ctx, f)
	start := f.trace.position()
	second := startBillingApplyWorker(t, ctx, f, billingApplyRefB, &secondRRN, nil)
	waiterPID := expectBillingServerWait(t, ctx, f, start, second, billingTeamLock, holderPID)
	release()
	first.await(t, ctx)
	second.await(t, ctx)

	final := time.Date(2026, time.March, 28, 10, 0, 0, 0, time.UTC)
	assertBillingLockSequence(t, f.trace, start, waiterPID, billingTeamLock, billingPaymentLock, billingSubscriptionLock)
	assertBillingSettlement(t, ctx, f, final,
		billingSettlement{payment: billingApplyPaymentA, begin: billingApplyUntil, end: billingApplyEnd, rrn: firstRRN},
		billingSettlement{payment: billingApplyPaymentB, begin: billingApplyEnd, end: final, rrn: secondRRN},
	)
}

func checkBillingApplyLockOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	f := openBillingApplyFixture(t, ctx)
	paymentHolder := holdBillingRow(t, ctx, f, billingProbePayment, billingApplyPaymentA)
	start := f.trace.position()
	rrn := "lock-order-receipt"
	worker := startBillingApplyWorker(t, ctx, f, billingApplyRefA, &rrn, nil)
	workerPID := expectBillingServerWait(t, ctx, f, start, worker, billingPaymentLock, paymentHolder.Conn().PgConn().PID())

	// While the payment is blocked, the team is already locked and another
	// backend can acquire the subscription immediately.
	assertBillingRowLocked(t, ctx, f, billingProbeTeam, portalTeamA)
	subHolder := holdBillingRow(t, ctx, f, billingProbeSub, portalSubA)
	if err := paymentHolder.Rollback(ctx); err != nil {
		t.Fatal("could not release the payment blocker")
	}

	if pid := expectBillingServerWait(t, ctx, f, start, worker, billingSubscriptionLock, subHolder.Conn().PgConn().PID()); pid != workerPID {
		t.Fatal("settlement changed physical sessions between its row locks")
	}
	assertBillingRowLocked(t, ctx, f, billingProbeTeam, portalTeamA)
	assertBillingRowLocked(t, ctx, f, billingProbePayment, billingApplyPaymentA)
	if err := subHolder.Rollback(ctx); err != nil {
		t.Fatal("could not release the subscription blocker")
	}
	worker.await(t, ctx)
	assertBillingLockSequence(t, f.trace, start, workerPID, billingTeamLock, billingPaymentLock, billingSubscriptionLock)
	assertBillingSettlement(t, ctx, f, billingApplyEnd, billingSettlement{
		payment: billingApplyPaymentA, begin: billingApplyUntil, end: billingApplyEnd, rrn: rrn,
	})
}

func expectBillingServerWait(t *testing.T, ctx context.Context, f billingApplyFixture, start int, worker *billingApplyWorker, lock string, blocker uint32) uint32 {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		f.trace.mu.Lock()
		var waiter uint32
		for _, command := range f.trace.commands[start:] {
			if strings.Contains(command.sql, lock) {
				waiter = command.pid
			}
		}
		f.trace.mu.Unlock()
		if waiter != 0 && waiter != blocker {
			const blocking = "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $2 AND wait_event_type = 'Lock' " +
				"AND strpos(query, $3) > 0 AND $1::integer = ANY (pg_blocking_pids(pid)))"
			var blocked bool
			err := f.observer.QueryRow(ctx, blocking, int32(blocker), int32(waiter), lock).Scan(&blocked)
			if err != nil {
				t.Fatal("could not inspect the PostgreSQL blocking relationship", err)
			}
			if blocked {
				return waiter
			}
		}
		select {
		case <-worker.done:
			t.Fatalf("settlement finished before PostgreSQL reported waiting on %q: %v", lock, worker.err)
		case <-ctx.Done():
			t.Fatalf("PostgreSQL did not report the expected waiter on %q", lock)
		case <-ticker.C:
		}
	}
}

func holdBillingRow(t *testing.T, ctx context.Context, f billingApplyFixture, statement, id string) pgx.Tx {
	t.Helper()
	conn, err := pgx.ConnectConfig(ctx, f.config.Copy())
	if err != nil {
		t.Fatal("could not open an independent PostgreSQL blocker")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(cleanup); err != nil {
			t.Error("could not close the independent PostgreSQL blocker")
		}
	})
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal("could not start the PostgreSQL blocker transaction")
	}
	t.Cleanup(func() { closeBillingProbe(t, tx) })
	var locked string
	if err := tx.QueryRow(ctx, statement, id).Scan(&locked); err != nil || locked != id {
		t.Fatalf("an independent PostgreSQL transaction could not acquire the expected row: %v", err)
	}
	return tx
}

func assertBillingRowLocked(t *testing.T, ctx context.Context, f billingApplyFixture, statement, id string) {
	t.Helper()
	probe, err := f.observer.Begin(ctx)
	if err != nil {
		t.Fatal("could not start the independent lock probe")
	}
	defer closeBillingProbe(t, probe)
	var locked string
	err = probe.QueryRow(ctx, statement, id).Scan(&locked)
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pgErr.Code != "55P03" {
		t.Fatalf("expected PostgreSQL lock_not_available for the held row: %v", err)
	}
}

func closeBillingProbe(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Error("could not release the PostgreSQL test row lock")
	}
}

func assertBillingLockSequence(t *testing.T, trace *portalTracer, start int, pid uint32, want ...string) {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	var got []string
	for _, command := range trace.commands[start:] {
		if command.pid != pid {
			continue
		}
		for _, lock := range []string{billingTeamLock, billingPaymentLock, billingSubscriptionLock} {
			if strings.Contains(command.sql, lock) {
				got = append(got, lock)
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected settlement row lock order: got %q, want %q", got, want)
	}
}

type billingSettlement struct {
	payment    string
	begin, end time.Time
	rrn        string
}

func assertBillingBeforeConcurrentCommit(t *testing.T, ctx context.Context, f billingApplyFixture) {
	t.Helper()
	assertBillingPending(t, ctx, f, billingApplyPaymentA)
	assertBillingPending(t, ctx, f, billingApplyPaymentB)
	var until time.Time
	if err := f.observer.QueryRow(ctx, "SELECT \"ValidUntil\" FROM team_subscriptions WHERE \"Id\" = $1", portalSubA).Scan(&until); err != nil || !until.Equal(billingApplyUntil) {
		t.Fatalf("the independent session could not see the original subscription before commit: %v", err)
	}
	assertBillingWriteCounts(t, ctx, f, 0)
}

func assertBillingPending(t *testing.T, ctx context.Context, f billingApplyFixture, payment string) {
	t.Helper()
	var status string
	var applied, from, until *time.Time
	var rrn *string
	err := f.observer.QueryRow(ctx, "SELECT \"Status\", \"AppliedAt\", \"AppliedPeriodFrom\", \"AppliedPeriodTo\", \"Rrn\" FROM billing_payments WHERE \"Id\" = $1", payment).
		Scan(&status, &applied, &from, &until, &rrn)
	if err != nil || status != "Pending" || applied != nil || from != nil || until != nil || rrn != nil {
		t.Fatalf("the independent session did not see an untouched pending payment: %v", err)
	}
}

func assertBillingSettlement(t *testing.T, ctx context.Context, f billingApplyFixture, final time.Time, settlements ...billingSettlement) {
	t.Helper()
	var until time.Time
	var status, mode, renewalMode string
	err := f.observer.QueryRow(ctx, "SELECT \"ValidUntil\", \"Status\", \"BillingMode\", \"RenewalMode\" FROM team_subscriptions WHERE \"Id\" = $1", portalSubA).
		Scan(&until, &status, &mode, &renewalMode)
	if err != nil || !until.Equal(final) || status != "Active" || mode != "Paid" || renewalMode != "Manual" {
		t.Fatalf("the independent session did not see the final active subscription: %v", err)
	}
	assertBillingWriteCounts(t, ctx, f, len(settlements))
	for _, expected := range settlements {
		assertSettledPayment(t, ctx, f, expected)
		assertSettlementEntries(t, ctx, f, expected)
	}
	if acquired := f.pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("settlement left %d pool connections acquired", acquired)
	}
}

func assertSettledPayment(t *testing.T, ctx context.Context, f billingApplyFixture, expected billingSettlement) {
	t.Helper()
	var applied, from, to time.Time
	var status, rrn string
	err := f.observer.QueryRow(ctx, "SELECT \"Status\", \"AppliedAt\", \"AppliedPeriodFrom\", \"AppliedPeriodTo\", \"Rrn\" FROM billing_payments WHERE \"Id\" = $1", expected.payment).
		Scan(&status, &applied, &from, &to, &rrn)
	if err != nil || status != "Succeeded" || rrn != expected.rrn || !applied.Equal(billingApplyNow) || !from.Equal(expected.begin) || !to.Equal(expected.end) {
		t.Fatalf("the committed payment does not match its exact settled interval and receipt: %v", err)
	}
}

func assertSettlementEntries(t *testing.T, ctx context.Context, f billingApplyFixture, expected billingSettlement) {
	t.Helper()
	const statement = "SELECT " +
		"(SELECT count(*) FROM subscription_renewals WHERE \"SubscriptionId\" = $1 AND \"ActorUserId\" = $2 " +
		"AND \"PeriodFrom\" = $3 AND \"PeriodTo\" = $4 AND \"CreatedAt\" = $5 AND \"Source\" = 'PaymentFuture'), " +
		"(SELECT count(*) FROM audit_log WHERE \"TeamId\" = $6 AND \"EntityId\" = $1 AND \"ActorUserId\" = $2 AND \"Timestamp\" = $5 " +
		"AND \"EntityType\" = 'TeamSubscription' AND \"Action\" = 'TEAM_SUBSCRIPTION_EXTENDED' " +
		"AND (\"DetailsJson\"->>'until')::timestamptz = $4 AND \"DetailsJson\"->>'tariff' = 'month' " +
		"AND \"DetailsJson\"->>'months' = '1' AND \"DetailsJson\"->>'source' = 'PaymentFuture'), " +
		"(SELECT count(*) FROM notification_outbox WHERE \"TeamId\" = $6 AND \"ProviderConnectionId\" = $7 AND \"AggregateId\" = $8 " +
		"AND \"DedupeKey\" = $9 AND \"CreatedAt\" = $5 AND \"Provider\" = 'Telegram' AND \"Kind\" = 'BillingPaymentSucceeded' " +
		"AND \"Status\" = 'Pending' AND \"Attempts\" = 0)"
	var renewals, audits, notifications int
	err := f.observer.QueryRow(ctx, statement, portalSubA, billingApplyActor, expected.begin, expected.end, billingApplyNow,
		portalTeamA, portalProviderA, expected.payment, billingApplyDedupeKey(expected.payment)).
		Scan(&renewals, &audits, &notifications)
	if err != nil || renewals != 1 || audits != 1 || notifications != 1 {
		t.Fatalf("the exact committed renewal, audit, and notification were not unique: got %d/%d/%d (%v)", renewals, audits, notifications, err)
	}
}

func assertBillingWriteCounts(t *testing.T, ctx context.Context, f billingApplyFixture, want int) {
	t.Helper()
	const statement = "SELECT (SELECT count(*) FROM subscription_renewals), (SELECT count(*) FROM audit_log), (SELECT count(*) FROM notification_outbox)"
	var renewals, audits, outbox int
	err := f.observer.QueryRow(ctx, statement).Scan(&renewals, &audits, &outbox)
	if err != nil || renewals != want || audits != want || outbox != want {
		t.Fatalf("unexpected total renewals, audit entries, and notifications: got %d/%d/%d, want %d each (%v)", renewals, audits, outbox, want, err)
	}
}
