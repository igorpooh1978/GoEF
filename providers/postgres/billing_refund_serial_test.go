package postgres_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func refundFixtureSnapshot(providerID string) billingRefundSnapshot {
	return billingRefundSnapshot{ProviderID: providerID, Currency: "RUB", AmountMinor: portalExactPrice}
}

func assertBillingRefundResult(t *testing.T, before, after billingRefundState, now, until time.Time, status string, audits int) {
	t.Helper()
	updatedAt := before.UpdatedAt
	if !until.Equal(before.Until) || status != before.Status {
		updatedAt = now
	}
	if after.RefundedAt == nil || !after.RefundedAt.Equal(now) || !after.Until.Equal(until) || !after.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("refund timestamp, subscription cutoff or update time differs: status=%q cutoff=%s updated=%s", after.Status, after.Until, after.UpdatedAt)
	}
	want := before
	want.Status, want.PaymentStatus, want.RefundedAt = status, "Refunded", after.RefundedAt
	want.Until, want.UpdatedAt = after.Until, after.UpdatedAt
	want.Audits += audits
	if !reflect.DeepEqual(after, want) {
		t.Fatalf("refund changed unrelated payment, renewal or outbox state: status=%q payment=%q renewals=%d audit=%d outbox=%d",
			after.Status, after.PaymentStatus, after.Renewals, after.Audits, len(after.Outbox))
	}
}

func assertBillingRefundAuditPeriod(t *testing.T, audit billingRefundAuditRow, from, to time.Time) {
	t.Helper()
	if audit.PeriodFrom == nil || !audit.PeriodFrom.Equal(from) || audit.PeriodTo == nil || !audit.PeriodTo.Equal(to) {
		t.Fatal("refund audit does not contain the credited period that was removed")
	}
}

func checkBillingRefundReplay(t *testing.T) {
	for _, entry := range []struct {
		name     string
		operator bool
	}{{"operator first", true}, {"provider first", false}} {
		t.Run(entry.name, func(t *testing.T) {
			ctx, fixture := billingApplyTestFixture(t)
			settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
			before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
			id := mustPortalUUID(t, billingApplyPaymentA)
			calls := 0
			position := fixture.trace.position()
			send := func(payment billingPaymentSnapshot) error {
				calls++
				if payment.ID != id || payment.ProviderID != billingApplyRefA || payment.AmountMinor != portalExactPrice ||
					payment.Currency != "RUB" || payment.Status != "Succeeded" || payment.RefundedAt != nil || payment.AppliedAt == nil {
					t.Fatal("fake sender did not receive the locked, settled payment")
				}
				if len(billingApplyWrites(fixture.trace, position)) != 0 {
					t.Fatal("refund writes were dispatched before the fake provider acknowledgement")
				}
				return nil
			}
			wantCalls := 0
			if entry.operator {
				wantCalls++
				result, err := runBillingRefund(ctx, fixture, id, portalExactPrice, billingRefundNow, send)
				if err != nil || result.ID != id || result.Status != "Refunded" || result.RefundedAt == nil || !result.RefundedAt.Equal(billingRefundNow) {
					t.Fatalf("first operator refund did not return the updated payment: %v", err)
				}
			} else if err := runBillingApplyRefund(ctx, fixture, refundFixtureSnapshot(billingApplyRefA), billingRefundNow); err != nil {
				t.Fatalf("first provider delivery failed: %v", err)
			}
			first := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
			assertBillingRefundResult(t, before, first, billingRefundNow, billingApplyUntil, "Active", 1)
			firstAudit := assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundShortened, billingRefundNow, billingApplyUntil)
			assertBillingRefundAuditPeriod(t, firstAudit, billingApplyUntil, billingApplyEnd)
			position = fixture.trace.position()
			later := billingRefundNow.Add(time.Hour)
			if _, err := runBillingRefund(ctx, fixture, id, portalExactPrice, later, send); !errors.Is(err, errBillingRefundAlreadyRefunded) {
				t.Fatalf("operator replay did not reject the recorded refund: %v", err)
			}
			if err := runBillingApplyRefund(ctx, fixture, refundFixtureSnapshot(billingApplyRefA), later); err != nil {
				t.Fatalf("duplicate provider delivery did not succeed as a no-op: %v", err)
			}
			if calls != wantCalls || len(billingApplyWrites(fixture.trace, position)) != 0 {
				t.Fatal("a replay called the fake provider or wrote another refund")
			}
			if replayed := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(replayed, first) {
				t.Fatal("a repeated refund changed durable payment or subscription state")
			}
			if audit := assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundShortened, billingRefundNow, billingApplyUntil); audit.ID != firstAudit.ID {
				t.Fatal("a repeated refund replaced the original audit")
			}
		})
	}
}

func checkBillingRefundRollback(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
	installBillingRefundAuditFailure(t, ctx, fixture.observer)
	before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	position := fixture.trace.position()
	calls := 0
	id := mustPortalUUID(t, billingApplyPaymentA)
	_, err := runBillingRefund(ctx, fixture, id, portalExactPrice, billingRefundNow, func(payment billingPaymentSnapshot) error {
		calls++
		if payment.ID != id || payment.Status != "Succeeded" || len(billingApplyWrites(fixture.trace, position)) != 0 {
			t.Fatal("fake provider was called with invalid payment state or after a local write")
		}
		return nil
	})
	if err == nil || calls != 1 {
		t.Fatalf("late audit rejection or single fake provider acknowledgement was lost: %v", err)
	}
	writes := billingApplyWrites(fixture.trace, position)
	if len(writes) != 3 {
		t.Fatalf("expected payment, subscription and audit writes once, got %d", len(writes))
	}
	for i, table := range []string{"billing_payments", "team_subscriptions", "audit_log"} {
		wantCode := ""
		if i == 2 {
			wantCode = "23514"
		}
		if !strings.Contains(writes[i].sql, table) || writes[i].pid != writes[0].pid || writes[i].code != wantCode {
			t.Fatalf("refund write %d did not use the same transaction and expected SQLSTATE", i+1)
		}
	}
	if failed := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(failed, before) {
		t.Fatal("late audit error left a durable refund or term change")
	}
	portalExec(t, ctx, fixture.observer, `ALTER TABLE audit_log DROP CONSTRAINT fixture_reject_refund_audit`)
	// This delivery represents confirmation of the refund already acknowledged
	// by the fake provider. It does not submit a second provider request.
	confirmedAt := billingRefundNow.Add(time.Hour)
	if err := runBillingApplyRefund(ctx, fixture, refundFixtureSnapshot(billingApplyRefA), confirmedAt); err != nil {
		t.Fatalf("delivery of the confirmed refund did not reconcile local state: %v", err)
	}
	state := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	assertBillingRefundResult(t, before, state, confirmedAt, billingApplyUntil, "Active", 1)
	assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundShortened, confirmedAt, billingApplyUntil)
}
