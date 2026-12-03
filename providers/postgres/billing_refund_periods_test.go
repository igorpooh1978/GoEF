package postgres_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func checkBillingRefundPeriods(t *testing.T) {
	t.Run("expiry at the exact restored cutoff", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
		verifyBillingRefundPeriod(t, ctx, fixture, billingApplyUntil, billingApplyUntil, "Expired", true, false)
	})
	t.Run("later purchased periods retain their duration", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		const thirdPayment = "018f4600-0000-7000-8000-000000000003"
		const thirdProviderID = "fixture-provider-c"
		portalExec(t, ctx, fixture.observer, `INSERT INTO billing_payments
			("Id","TeamId","TariffCode","PeriodMonths","AmountMinor","Currency","ProviderPaymentId","Status","CreatedByUserId","CreatedAt")
			SELECT $2,"TeamId","TariffCode","PeriodMonths","AmountMinor","Currency",$3,'Pending',"CreatedByUserId","CreatedAt"
			FROM billing_payments WHERE "Id"=$1`, billingApplyPaymentB, thirdPayment, thirdProviderID)
		for i, provider := range []string{billingApplyRefA, billingApplyRefB, thirdProviderID} {
			settleBillingRefundFixture(t, ctx, fixture, provider, billingApplyNow.Add(time.Duration(i)*time.Minute))
		}
		april := time.Date(2026, 4, 28, 10, 0, 0, 0, time.UTC)
		if state := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !state.Until.Equal(april) || state.Renewals != 3 {
			t.Fatal("three settled credits did not reach April 28")
		}
		laterPayments := []billingPaymentLookup{{ID: billingApplyPaymentB}, {ID: thirdPayment}}
		before := make([]*billingPaymentSnapshot, len(laterPayments))
		for i, lookup := range laterPayments {
			before[i] = nativeBillingPayment(t, ctx, fixture.observer, lookup)
			if before[i] == nil || before[i].Status != "Succeeded" {
				t.Fatal("later payment was not settled before the refund")
			}
		}
		march := time.Date(2026, 3, 31, 10, 0, 0, 0, time.UTC)
		verifyBillingRefundPeriod(t, ctx, fixture, billingRefundNow, march, "Active", true, false)
		for i, lookup := range laterPayments {
			if after := nativeBillingPayment(t, ctx, fixture.observer, lookup); !reflect.DeepEqual(after, before[i]) {
				t.Fatal("refunding the first payment changed a later payment's credited interval")
			}
		}
	})
	for _, historical := range []struct {
		name, clear, change string
		args                []any
		shorten, lookUp     bool
	}{
		{"unique legacy renewal", `"AppliedPeriodFrom"=NULL,"AppliedPeriodTo"=NULL`, "", nil, true, true},
		{"partial explicit record falls back", `"AppliedPeriodTo"=NULL`, "", nil, true, true},
		{"invalid explicit interval skips fallback", `"AppliedPeriodTo"="AppliedPeriodFrom"`, "", nil, false, false},
		{"absent legacy renewal", `"AppliedPeriodFrom"=NULL,"AppliedPeriodTo"=NULL`,
			`DELETE FROM subscription_renewals WHERE "SubscriptionId"=$1`, []any{portalSubA}, false, true},
		{"multiple matching renewals", `"AppliedPeriodFrom"=NULL,"AppliedPeriodTo"=NULL`,
			`INSERT INTO subscription_renewals ("Id","SubscriptionId","PeriodFrom","PeriodTo","Source","ActorUserId","CreatedAt")
			 SELECT '018f4600-0000-7000-8000-000000000004',"SubscriptionId","PeriodTo","PeriodTo"+interval '1 month',"Source","ActorUserId","CreatedAt"
			 FROM subscription_renewals WHERE "SubscriptionId"=$1`, []any{portalSubA}, false, true},
		{"competing settled payment with same actor and application time", `"AppliedPeriodFrom"=NULL,"AppliedPeriodTo"=NULL`,
			`UPDATE billing_payments SET "Status"='Succeeded',"AppliedAt"=$2 WHERE "Id"=$1`, []any{billingApplyPaymentB, billingApplyNow}, false, true},
	} {
		t.Run(historical.name, func(t *testing.T) {
			ctx, fixture := billingApplyTestFixture(t)
			settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
			portalExec(t, ctx, fixture.observer, `UPDATE billing_payments SET `+historical.clear+` WHERE "Id"=$1`, billingApplyPaymentA)
			if historical.change != "" {
				portalExec(t, ctx, fixture.observer, historical.change, historical.args...)
			}
			until := billingApplyEnd
			if historical.shorten {
				until = billingApplyUntil
			}
			verifyBillingRefundPeriod(t, ctx, fixture, billingRefundNow, until, "Active", historical.shorten, historical.lookUp)
		})
	}
	t.Run("nonpositive months only record the refund", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
		portalExec(t, ctx, fixture.observer, `UPDATE billing_payments SET "PeriodMonths"=0 WHERE "Id"=$1`, billingApplyPaymentA)
		before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
		start := fixture.trace.position()
		if err := runBillingApplyRefund(ctx, fixture, refundFixtureSnapshot(billingApplyRefA), billingRefundNow); err != nil {
			t.Fatal(err)
		}
		after := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
		assertBillingRefundResult(t, before, after, billingRefundNow, billingApplyEnd, "Active", 0)
		if writes := billingApplyWrites(fixture.trace, start); len(writes) != 1 || !strings.Contains(writes[0].sql, "billing_payments") {
			t.Fatal("payment with no credited months did not write only the refund marker")
		}
	})
}

func verifyBillingRefundPeriod(t *testing.T, ctx context.Context, fixture billingApplyFixture, now, until time.Time, status string, shortened, lookUp bool) {
	t.Helper()
	before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	start := fixture.trace.position()
	if err := runBillingApplyRefund(ctx, fixture, refundFixtureSnapshot(billingApplyRefA), now); err != nil {
		t.Fatalf("confirmed refund failed: %v", err)
	}
	after := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	assertBillingRefundResult(t, before, after, now, until, status, 1)
	if shortened {
		audit := assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundShortened, now, until)
		assertBillingRefundAuditPeriod(t, audit, billingApplyUntil, billingApplyEnd)
	} else {
		audit := assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundUnknown, now, until)
		if audit.PeriodFrom != nil || audit.PeriodTo != nil {
			t.Fatal("an unknown credited period produced synthetic refund period endpoints")
		}
	}
	fixture.trace.mu.Lock()
	defer fixture.trace.mu.Unlock()
	count := 0
	for _, command := range fixture.trace.commands[start:] {
		if command.sql == billingRefundHistoricalPeriod {
			count++
			if len(command.args) != 5 || command.code != "" {
				t.Fatal("historical refund lookup did not execute with its five typed parameters")
			}
		}
	}
	if count > 1 || (count == 1) != lookUp {
		t.Fatal("historical lookup was bypassed or repeated for the wrong credited-period shape")
	}
}
