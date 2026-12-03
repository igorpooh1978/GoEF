package postgres_test

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

func checkBillingRefundGuards(t *testing.T) {
	t.Run("operator guards and sender failure", checkBillingRefundOperatorGuards)
	t.Run("provider confirmation guards", checkBillingRefundProviderGuards)
	t.Run("missing subscription prevents the sender", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
		portalExec(t, ctx, fixture.observer, `DELETE FROM subscription_renewals WHERE "SubscriptionId"=$1`, portalSubA)
		portalExec(t, ctx, fixture.observer, `DELETE FROM team_subscriptions WHERE "Id"=$1`, portalSubA)
		lookup := billingPaymentLookup{ID: billingApplyPaymentA}
		before := nativeBillingPayment(t, ctx, fixture.observer, lookup)
		if before == nil || before.Status != "Succeeded" || before.AppliedAt == nil {
			t.Fatal("expected a settled payment with no subscription")
		}
		position := fixture.trace.position()
		calls := 0
		_, err := runBillingRefund(ctx, fixture, before.ID, portalExactPrice, billingRefundNow, func(billingPaymentSnapshot) error {
			calls++
			return nil
		})
		if !errors.Is(err, sql.ErrNoRows) || calls != 0 || len(billingApplyWrites(fixture.trace, position)) != 0 {
			t.Fatalf("missing subscription reached the refund sender or local writes: %v", err)
		}
		if after := nativeBillingPayment(t, ctx, fixture.observer, lookup); !reflect.DeepEqual(after, before) {
			t.Fatal("missing subscription changed the settled payment")
		}
	})
	t.Run("pending confirmation eventually settles", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		pending := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
		snapshot := refundFixtureSnapshot(billingApplyRefA)
		if err := runBillingApplyRefund(ctx, fixture, snapshot, billingRefundNow); !errors.Is(err, errBillingRefundUnsettled) {
			t.Fatalf("pending payment did not request another confirmed delivery: %v", err)
		}
		if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(got, pending) {
			t.Fatal("confirmed notification before local settlement changed the payment")
		}
		settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
		before := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
		if err := runBillingApplyRefund(ctx, fixture, snapshot, billingRefundNow); err != nil {
			t.Fatalf("confirmed refund after settlement failed: %v", err)
		}
		first := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
		assertBillingRefundResult(t, before, first, billingRefundNow, billingApplyUntil, "Active", 1)
		if err := runBillingApplyRefund(ctx, fixture, snapshot, billingRefundNow); err != nil {
			t.Fatalf("repeated delivery after settlement failed: %v", err)
		}
		if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(got, first) {
			t.Fatal("repeated delivery changed the acknowledged refund")
		}
		assertBillingRefundAudit(t, ctx, fixture.observer, billingApplyPaymentA, billingRefundShortened, billingRefundNow, billingApplyUntil)
	})
}

func checkBillingRefundOperatorGuards(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
	beforeA := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	beforeB := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentB)
	senderFailure := errors.New("fixture sender did not acknowledge the refund")
	for _, test := range []struct {
		name, id string
		amount   int64
		want     error
		calls    int
	}{
		{"missing payment", billingUnknownID, portalExactPrice, errBillingRefundMissing, 0},
		{"pending payment", billingApplyPaymentB, portalExactPrice, errBillingRefundNotRefundable, 0},
		{"amount mismatch", billingApplyPaymentA, portalExactPrice - 1, errBillingRefundAmount, 0},
		{"sender failure", billingApplyPaymentA, portalExactPrice, senderFailure, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := fixture.trace.position()
			calls := 0
			id := mustPortalUUID(t, test.id)
			_, err := runBillingRefund(ctx, fixture, id, test.amount, billingRefundNow, func(payment billingPaymentSnapshot) error {
				calls++
				if payment.ID != id || payment.Status != "Succeeded" || payment.AppliedAt == nil || payment.RefundedAt != nil {
					t.Fatal("fake sender received a payment that was not eligible for refund")
				}
				return senderFailure
			})
			if !errors.Is(err, test.want) || calls != test.calls || len(billingApplyWrites(fixture.trace, start)) != 0 {
				t.Fatalf("guard returned %v with %d fake sender calls", err, calls)
			}
			if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(got, beforeA) {
				t.Fatal("guard or fake sender failure changed the settled payment")
			}
			if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentB); !reflect.DeepEqual(got, beforeB) {
				t.Fatal("guard changed the pending payment")
			}
		})
	}
}

func checkBillingRefundProviderGuards(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	settleBillingRefundFixture(t, ctx, fixture, billingApplyRefA, billingApplyNow)
	beforeA := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA)
	for _, test := range []struct {
		name, state, providerID, currency string
		amount                            int64
		want                              error
	}{
		{"missing reference", "Pending", "missing-provider-refund", "RUB", portalExactPrice, nil},
		{"different currency", "Pending", billingApplyRefA, "USD", portalExactPrice, nil},
		{"different settled amount", "Pending", billingApplyRefA, "RUB", portalExactPrice - 1, nil},
		{"different pending amount", "Pending", billingApplyRefB, "RUB", portalExactPrice - 1, nil},
		{"pending is unsettled", "Pending", billingApplyRefB, "RUB", portalExactPrice, errBillingRefundUnsettled},
		{"canceled payment", "Canceled", billingApplyRefB, "RUB", portalExactPrice, nil},
		{"succeeded without a settlement time", "Succeeded", billingApplyRefB, "RUB", portalExactPrice, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			portalExec(t, ctx, fixture.observer, `UPDATE billing_payments SET "Status"=$2 WHERE "Id"=$1`, billingApplyPaymentB, test.state)
			beforeB := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentB)
			position := fixture.trace.position()
			snapshot := billingRefundSnapshot{ProviderID: test.providerID, Currency: test.currency, AmountMinor: test.amount}
			if err := runBillingApplyRefund(ctx, fixture, snapshot, billingRefundNow); !errors.Is(err, test.want) {
				t.Fatalf("provider guard returned %v, want %v", err, test.want)
			}
			if len(billingApplyWrites(fixture.trace, position)) != 0 {
				t.Fatal("provider guard dispatched a local refund command")
			}
			if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(got, beforeA) {
				t.Fatal("provider guard changed the settled payment")
			}
			if got := readBillingRefundState(t, ctx, fixture.observer, billingApplyPaymentB); !reflect.DeepEqual(got, beforeB) {
				t.Fatal("provider guard changed the other payment")
			}
		})
	}
}
