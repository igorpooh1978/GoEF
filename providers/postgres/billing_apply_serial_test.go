package postgres_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/transaction"
)

func billingApplyTestFixture(t *testing.T) (context.Context, billingApplyFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	return ctx, openBillingApplyFixture(t, ctx)
}

func applyFixtureSuccess() billingApplySnapshot {
	return billingApplySnapshot{ProviderID: billingApplyRefA, Status: "Succeeded", Currency: "RUB", AmountMinor: portalExactPrice}
}

func assertBillingApplyPaid(t *testing.T, state billingApplyState, now, periodFrom, periodTo time.Time) {
	t.Helper()
	if state.Status != "Active" || state.BillingMode != "Paid" || state.RenewalMode != "Manual" ||
		!state.Until.Equal(periodTo) || !state.UpdatedAt.Equal(now) || state.PaymentStatus != "Succeeded" ||
		state.AppliedAt == nil || !state.AppliedAt.Equal(now) || state.PeriodFrom == nil || !state.PeriodFrom.Equal(periodFrom) ||
		state.PeriodTo == nil || !state.PeriodTo.Equal(periodTo) || state.Renewals != 1 || state.Audits != 1 {
		t.Fatalf("durable settlement differs: %+v", state)
	}
}

func assertBillingApplyNotification(t *testing.T, row billingApplyOutboxRow, target, provider string, now time.Time) {
	t.Helper()
	if row.TargetID != target || row.Provider != provider || row.Kind != "BillingPaymentSucceeded" || row.Status != "Pending" ||
		row.Key != billingApplyDedupeKey(billingApplyPaymentA) || !row.CreatedAt.Equal(now) || row.Attempts != 0 ||
		strings.TrimSpace(row.Title) == "" || !strings.Contains(row.Body, "Monthly") {
		t.Fatalf("durable outbox notification differs for %s: %+v", target, row)
	}
	if id := mustPortalUUID(t, row.ID); id[6]>>4 != 7 {
		t.Fatal("notification ID is not a UUIDv7")
	}
	if (provider == "Telegram") != (row.Button != nil) || (row.Button != nil && strings.TrimSpace(*row.Button) == "") {
		t.Fatal("notification button does not match the provider")
	}
}

func checkBillingApplyReplay(t *testing.T) {
	t.Run("month end and replay", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		notifications := billingApplyNotifications{TelegramEnabled: true}
		before := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
		snapshot := applyFixtureSuccess()
		observedBeforeCommit := false
		err := runBillingApply(ctx, fixture, snapshot, notifications, billingApplyNow, func(ctx context.Context, _ *transaction.Tx) error {
			observedBeforeCommit = true
			if pending := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(before, pending) {
				t.Fatal("independent reader observed an uncommitted settlement")
			}
			return nil
		})
		if err != nil || !observedBeforeCommit {
			t.Fatalf("successful settlement did not reach commit: %v", err)
		}
		paid := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
		assertBillingApplyPaid(t, paid, billingApplyNow, billingApplyUntil, billingApplyEnd)
		assertBillingApplyRecords(t, ctx, fixture.observer, billingApplyNow, billingApplyUntil, billingApplyEnd)
		if paid.RRN != nil || len(paid.Outbox) != 1 {
			t.Fatal("settlement did not create exactly one initial notification with a blank RRN")
		}
		assertBillingApplyNotification(t, paid.Outbox[0], portalProviderA, "Telegram", billingApplyNow)
		for _, replay := range []struct {
			name             string
			incoming, stored *string
			backfill         bool
		}{
			{"blank replay", new(" \t"), nil, false},
			{"RRN backfill", new("fixture-rrn"), new("fixture-rrn"), true},
			{"nonblank RRN survives replay", new("replacement-rrn"), new("fixture-rrn"), false},
		} {
			t.Run(replay.name, func(t *testing.T) {
				snapshot.RRN = replay.incoming
				position := fixture.trace.position()
				if err := runBillingApply(ctx, fixture, snapshot, notifications, billingApplyNow.Add(time.Minute), nil); err != nil {
					t.Fatalf("replay failed: %v", err)
				}
				want := paid
				want.RRN = replay.stored
				if got := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(got, want) {
					t.Fatalf("replay changed more than the missing RRN: %+v", got)
				}
				mutations := billingApplyWrites(fixture.trace, position)
				if replay.backfill {
					if len(mutations) != 1 || !strings.Contains(mutations[0].sql, `"Rrn"`) {
						t.Fatal("replay backfill did not issue exactly one RRN update")
					}
				} else if len(mutations) != 0 {
					t.Fatal("applied payment was written again during replay")
				}
			})
		}
		assertBillingApplyRecords(t, ctx, fixture.observer, billingApplyNow, billingApplyUntil, billingApplyEnd)
	})
	t.Run("already expired", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		now := time.Date(2026, 3, 7, 10, 0, 0, 0, time.UTC)
		until := time.Date(2026, 4, 7, 10, 0, 0, 0, time.UTC)
		if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), billingApplyNotifications{}, now, nil); err != nil {
			t.Fatalf("could not settle overdue subscription: %v", err)
		}
		state := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
		assertBillingApplyPaid(t, state, now, now, until)
		assertBillingApplyRecords(t, ctx, fixture.observer, now, now, until)
		if len(state.Outbox) != 0 {
			t.Fatal("disabled providers did not suppress notifications")
		}
	})
}

func checkBillingApplyConflict(t *testing.T) {
	t.Run("existing destination key", checkBillingApplyOutboxConflict)
	t.Run("existing credited interval", checkBillingApplyRenewalConflict)
}

func checkBillingApplyOutboxConflict(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	const existingID = "018f4400-0000-7000-8000-000000000004"
	portalExec(t, ctx, fixture.observer, portalOutboxSQL, existingID, portalTeamA, portalProviderA, billingApplyPaymentA,
		billingApplyDedupeKey(billingApplyPaymentA), billingApplyNow.Add(-time.Hour))
	before := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	if before.AppliedAt != nil || before.PaymentStatus != "Pending" || len(before.Outbox) != 1 {
		t.Fatal("dedupe fixture must have a pending, unapplied payment and one independently seeded notice")
	}
	position := fixture.trace.position()
	if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), billingApplyNotifications{TelegramEnabled: true}, billingApplyNow, nil); err != nil {
		t.Fatalf("settlement failed on an existing outbox key: %v", err)
	}
	after := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	assertBillingApplyPaid(t, after, billingApplyNow, billingApplyUntil, billingApplyEnd)
	assertBillingApplyRecords(t, ctx, fixture.observer, billingApplyNow, billingApplyUntil, billingApplyEnd)
	if !reflect.DeepEqual(before.Outbox, after.Outbox) {
		t.Fatal("the existing provider/dedupe-key notification was replaced or duplicated")
	}
	if writes := billingApplyWrites(fixture.trace, position); len(writes) != 5 ||
		!strings.Contains(strings.ToUpper(writes[4].sql), "ON CONFLICT") || writes[4].code != "" {
		t.Fatal("the unapplied payment did not reach the outbox insert and its unique-key conflict clause")
	}
}

func checkBillingApplyRenewalConflict(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	const original = "018f4400-0000-7000-8000-000000000005"
	portalExec(t, ctx, fixture.observer, `INSERT INTO subscription_renewals
		("Id","SubscriptionId","PeriodFrom","PeriodTo","Source","ActorUserId","CreatedAt")
		VALUES($1,$2,$3,$4,'PaymentFuture',$5,$6)`,
		original, portalSubA, billingApplyUntil, billingApplyEnd, billingApplyActor, billingApplyNow.Add(-time.Hour))

	if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), billingApplyNotifications{TelegramEnabled: true}, billingApplyNow, nil); err != nil {
		t.Fatalf("settlement failed on an existing credited interval: %v", err)
	}
	settled := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	assertBillingApplyPaid(t, settled, billingApplyNow, billingApplyUntil, billingApplyEnd)
	var retained string
	if err := fixture.observer.QueryRow(ctx, `SELECT "Id"::text FROM subscription_renewals WHERE "SubscriptionId"=$1`, portalSubA).Scan(&retained); err != nil {
		t.Fatalf("read retained renewal: %v", err)
	}
	if retained != original || len(settled.Outbox) != 1 {
		t.Fatal("settlement must retain the existing interval and add the new payment audit and outbox row")
	}
	assertBillingApplyNotification(t, settled.Outbox[0], portalProviderA, "Telegram", billingApplyNow)
}

func checkBillingApplyRollback(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	const maxTarget = "018f4400-0000-7000-8000-000000000010"
	portalExec(t, ctx, fixture.observer, `INSERT INTO provider_connections ("Id","TeamId","Provider","State","Purpose")
		VALUES ($1,$2,'Max','Active','Both')`, maxTarget, portalTeamA)
	// Reject the second insert regardless of the database's destination order.
	portalExec(t, ctx, fixture.observer, `
		CREATE FUNCTION fixture_reject_second_outbox() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM notification_outbox WHERE "AggregateId" = NEW."AggregateId") THEN
				RAISE check_violation USING MESSAGE = 'fixture rejects the second notification';
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER fixture_reject_outbox BEFORE INSERT ON notification_outbox
		FOR EACH ROW EXECUTE FUNCTION fixture_reject_second_outbox()
	`)
	before := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	position := fixture.trace.position()
	notifications := billingApplyNotifications{MaxEnabled: true, TelegramEnabled: true}
	commitReached := false
	err := runBillingApply(ctx, fixture, applyFixtureSuccess(), notifications, billingApplyNow, func(context.Context, *transaction.Tx) error {
		commitReached = true
		return nil
	})
	if err == nil || commitReached {
		t.Fatal("late outbox failure did not prevent the settlement commit")
	}
	writes := billingApplyWrites(fixture.trace, position)
	if len(writes) != 6 {
		t.Fatalf("expected four settlement writes and two outbox inserts, got %d", len(writes))
	}
	for i, table := range []string{"team_subscriptions", "subscription_renewals", "audit_log", "billing_payments", "notification_outbox", "notification_outbox"} {
		wantCode := ""
		if i == 5 {
			wantCode = "23514"
		}
		if !strings.Contains(writes[i].sql, table) || writes[i].code != wantCode || writes[i].pid != writes[0].pid {
			t.Fatalf("write %d did not reach %s in the expected order, SQLSTATE %s", i+1, table, writes[i].code)
		}
	}
	if after := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(after, before) {
		t.Fatalf("failed settlement left durable changes: %+v", after)
	}
	portalExec(t, ctx, fixture.observer, `DROP TRIGGER fixture_reject_outbox ON notification_outbox`)
	if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), notifications, billingApplyNow, nil); err != nil {
		t.Fatalf("fresh application retry failed: %v", err)
	}
	retried := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	assertBillingApplyPaid(t, retried, billingApplyNow, billingApplyUntil, billingApplyEnd)
	assertBillingApplyRecords(t, ctx, fixture.observer, billingApplyNow, billingApplyUntil, billingApplyEnd)
	targets := map[string]string{portalProviderA: "Telegram", maxTarget: "Max"}
	for _, row := range retried.Outbox {
		provider, required := targets[row.TargetID]
		if !required {
			t.Fatal("retry notified an unexpected or duplicate destination")
		}
		assertBillingApplyNotification(t, row, row.TargetID, provider, billingApplyNow)
		delete(targets, row.TargetID)
	}
	if len(targets) != 0 {
		t.Fatal("successful external retry must notify both destinations exactly once")
	}
}

func checkBillingApplyGuards(t *testing.T) {
	ctx, fixture := billingApplyTestFixture(t)
	initial := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
	notifications := billingApplyNotifications{MaxEnabled: true, TelegramEnabled: true}
	for _, test := range []struct {
		name                   string
		provider, status, code string
		amount                 int64
		cancel                 bool
	}{
		{"missing payment", "missing-provider-payment", "Succeeded", "RUB", portalExactPrice, false},
		{"different amount", billingApplyRefA, "Succeeded", "RUB", portalExactPrice + 1, false},
		{"different currency", billingApplyRefA, "Succeeded", "USD", portalExactPrice, false},
		{"incorrect cancellation amount", billingApplyRefA, "Canceled", "RUB", portalExactPrice + 1, false},
		{"nonterminal status", billingApplyRefA, "Pending", "RUB", portalExactPrice, false},
		{"canceled payment", billingApplyRefA, "Canceled", "RUB", portalExactPrice, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := billingApplySnapshot{ProviderID: test.provider, Status: test.status, Currency: test.code, AmountMinor: test.amount}
			position := fixture.trace.position()
			if err := runBillingApply(ctx, fixture, snapshot, notifications, billingApplyNow, nil); err != nil {
				t.Fatalf("guard returned an unexpected error: %v", err)
			}
			want := initial
			mutations := billingApplyWrites(fixture.trace, position)
			if test.cancel {
				want.PaymentStatus = "Canceled"
				if len(mutations) != 1 || !strings.Contains(mutations[0].sql, "billing_payments") {
					t.Fatal("cancel transition did not write only the payment status")
				}
			} else if len(mutations) != 0 {
				t.Fatal("rejected status or mismatched snapshot dispatched a settlement write")
			}
			if state := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(state, want) {
				t.Fatalf("guard left unexpected durable changes: %+v", state)
			}
		})
	}
	for _, test := range []struct{ name, change string }{
		{"missing tariff", `UPDATE billing_payments SET "TariffCode"='missing-tariff' WHERE "Id"=$1`},
		{"nonextendable tariff", `UPDATE billing_tariffs SET "PeriodMonths"=0 WHERE "Code"=(SELECT "TariffCode" FROM billing_payments WHERE "Id"=$1)`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, fixture := billingApplyTestFixture(t)
			portalExec(t, ctx, fixture.observer, test.change, billingApplyPaymentA)
			initial := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
			position := fixture.trace.position()
			if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), notifications, billingApplyNow, nil); err == nil {
				t.Fatal("invalid tariff did not reject settlement")
			}
			if len(billingApplyWrites(fixture.trace, position)) != 0 {
				t.Fatal("invalid tariff dispatched a write")
			}
			if state := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA); !reflect.DeepEqual(state, initial) {
				t.Fatal("invalid tariff left durable changes")
			}
		})
	}
	t.Run("missing subscription", func(t *testing.T) {
		ctx, fixture := billingApplyTestFixture(t)
		portalExec(t, ctx, fixture.observer, `DELETE FROM team_subscriptions WHERE "Id"=$1`, portalSubA)
		position := fixture.trace.position()
		if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), notifications, billingApplyNow, nil); err == nil {
			t.Fatal("missing subscription did not reject settlement")
		}
		if len(billingApplyWrites(fixture.trace, position)) != 0 {
			t.Fatal("missing subscription dispatched a settlement write")
		}
	})
}

func checkBillingApplyRouting(t *testing.T) {
	const maxTarget = "018f4400-0000-7000-8000-000000000010"
	for _, test := range []struct {
		name, pack, suspendedTeam string
		maxOn, telegramOn         bool
		want                      []string
	}{
		{"eligible active notification targets", "MaxTelegram", portalTeamB, true, true, []string{portalProviderA, maxTarget}},
		{"deployment configuration", "MaxTelegram", "", false, true, []string{portalProviderA}},
		{"provider package", "Max", "", true, true, []string{maxTarget}},
		{"team suspension", "MaxTelegram", portalTeamA, true, true, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, fixture := billingApplyTestFixture(t)
			portalExec(t, ctx, fixture.observer, `UPDATE subscription_plans SET "ProviderPackage"=$2
				WHERE "Id"=(SELECT "PlanId" FROM team_subscriptions WHERE "Id"=$1)`, portalSubA, test.pack)
			portalExec(t, ctx, fixture.observer, `INSERT INTO provider_connections ("Id","TeamId","Provider","State","Purpose")
				VALUES ($1,$2,'Max','Active','Both'),
				('018f4400-0000-7000-8000-000000000011',$2,'Telegram','DisabledByPlan','Notifications'),
				('018f4400-0000-7000-8000-000000000012',$2,'Telegram','Active','Membership'),
				('018f4400-0000-7000-8000-000000000013',$3,'Telegram','Active','Notifications')`, maxTarget, portalTeamA, portalTeamB)
			if test.suspendedTeam != "" {
				portalExec(t, ctx, fixture.observer, `INSERT INTO team_service_states ("TeamId","IsSuspended","UpdatedAt") VALUES ($1,true,$2)`,
					test.suspendedTeam, billingApplyNow)
			}
			notifications := billingApplyNotifications{MaxEnabled: test.maxOn, TelegramEnabled: test.telegramOn}
			if err := runBillingApply(ctx, fixture, applyFixtureSuccess(), notifications, billingApplyNow, nil); err != nil {
				t.Fatalf("settlement with configured notification routing failed: %v", err)
			}
			state := readBillingApplyState(t, ctx, fixture.observer, billingApplyPaymentA)
			assertBillingApplyPaid(t, state, billingApplyNow, billingApplyUntil, billingApplyEnd)
			if len(state.Outbox) != len(test.want) {
				t.Fatalf("notification routing produced %d rows, want %d", len(state.Outbox), len(test.want))
			}
			for i, target := range test.want {
				provider := "Telegram"
				if target == maxTarget {
					provider = "Max"
				}
				assertBillingApplyNotification(t, state.Outbox[i], target, provider, billingApplyNow)
			}
		})
	}
}

func billingApplyWrites(trace *portalTracer, start int) []portalCommand {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	commands := slices.Clone(trace.commands[start:])
	return slices.DeleteFunc(commands, func(command portalCommand) bool {
		statement := strings.ToUpper(strings.TrimSpace(command.sql))
		return !strings.HasPrefix(statement, "INSERT ") && !strings.HasPrefix(statement, "UPDATE ")
	})
}
