package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/igorpooh1978/GoEF/providers/postgres"
)

type billingReferenceResult struct {
	Payments  []*billingPaymentSnapshot   `json:"payments"`
	Checkouts [][]billingCheckoutSnapshot `json:"checkouts"`
	Commands  []billingEFCommand          `json:"commands"`
}

type billingEFCommand struct {
	SQL            string `json:"sql"`
	ParameterCount int    `json:"parameterCount"`
}

func TestPaymentBillingPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	fixture := openBillingPaymentFixture(t, ctx)
	tracer := new(portalTracer)
	config := fixture.config.Copy()
	config.Tracer = tracer
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error("could not close the billing comparison database/sql pool")
		}
	})
	backend, err := postgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	compiler := postgres.Compiler{Schema: fixture.schema}
	payments := portalTable[billingPaymentRow](t, "billing_payments")
	paymentQuery := buildBillingPaymentQuery(t, payments)
	lookups := []struct {
		name, id string
		input    billingPaymentLookup
	}{
		{"matched tariff", billingFirstID, billingPaymentLookup{ID: billingFirstID, TeamID: portalTeamA}},
		{"missing tariff", billingSecondID, billingPaymentLookup{ID: billingSecondID, TeamID: portalTeamB}},
		{"nullable checkout and settlement fields populated", billingSettledID, billingPaymentLookup{ID: billingSettledID, TeamID: portalTeamA}},
		{"wrong team", "", billingPaymentLookup{ID: billingFirstID, TeamID: portalTeamB}},
		{"by provider", billingFirstID, billingPaymentLookup{ProviderID: billingKnownProvider}},
		{"unknown provider", "", billingPaymentLookup{ProviderID: "provider absent's reference"}},
		{"by payment ID", billingSecondID, billingPaymentLookup{ID: billingSecondID}},
		{"unknown payment ID", "", billingPaymentLookup{ID: billingUnknownID}},
	}
	pages := billingCheckoutCases()
	input := billingReferenceInput{Payments: make([]billingPaymentLookup, len(lookups)), Checkouts: make([]billingCheckoutPage, len(pages))}
	for i, lookup := range lookups {
		input.Payments[i] = lookup.input
	}
	for i, page := range pages {
		input.Checkouts[i] = page.input
	}
	ef := runBillingEF(t, ctx, fixture.schema, input)

	comparePayment := func(t *testing.T, index int) *billingPaymentSnapshot {
		t.Helper()
		lookup := lookups[index]
		selection := selectPortal[billingPaymentSnapshot](t, compiler, paymentQuery.lookup(t, lookup.input), paymentQuery.projections...)
		before := tracer.position()
		row, found, err := selection.Fetch(ctx, backend)
		if err != nil || found != (lookup.id != "") || (found && row.ID.String() != lookup.id) {
			t.Fatalf("GoEF lookup did not match the fixture ID: found %t, err %v", found, err)
		}
		var goef *billingPaymentSnapshot
		if found {
			goef = normalizeBillingPayment(&row)
		}
		native := nativeBillingPayment(t, ctx, fixture.observer, lookup.input)
		assertBillingPaymentsMatch(t, goef, native, normalizeBillingPayment(ef.Payments[index]))
		command := tracer.selectSince(t, before, ` INNER JOIN `, ` LEFT JOIN `, `COALESCE(t2."Title", t0."TariffCode")`,
			`ON t0."TeamId" = t1."Id"`, `ON t0."TariffCode" = t2."Code"`)
		assertBillingPaymentSQL(t, lookup.input, command, ef.Commands[index])
		return goef
	}
	t.Run("LINQ-BILLING-PG-001-S01", func(t *testing.T) {
		matched := comparePayment(t, 0)
		if matched == nil || matched.TariffTitle != "Monthly" || matched.TeamName != "First team" || matched.AmountMinor != portalExactPrice ||
			matched.PeriodMonths != 1 || matched.ConfirmationURL == nil || *matched.ConfirmationURL != "https://checkout.example.invalid/first" ||
			matched.RRN != nil || matched.AppliedAt != nil || matched.CreatedAt.Nanosecond() != 123456000 ||
			matched.ID[6]>>4 != 7 || matched.ActorID[6]>>4 != 4 {
			t.Fatal("matched payment lost its title, exact amount, optional fields, timestamps or UUIDs")
		}
		missing := comparePayment(t, 1)
		if missing == nil || missing.TariffTitle != "legacy-tariff" || missing.TeamName != "Second team" || missing.ConfirmationURL != nil || missing.AppliedAt != nil {
			t.Fatal("unmatched tariff fallback or payment nullability differed")
		}
		settled := comparePayment(t, 2)
		if settled == nil || settled.ConfirmationURL == nil || *settled.ConfirmationURL != "" || settled.RRN == nil || *settled.RRN != "REF-000012" ||
			settled.AppliedAt == nil || settled.RefundedAt == nil || settled.AppliedPeriodFrom == nil || settled.AppliedPeriodTo == nil {
			t.Fatal("SQL NULL, empty text or populated settlement data was lost")
		}
		// The same non-null tariff title field becomes nullable after LEFT JOIN.
		type nullableTitle struct{ TariffTitle *string }
		for i, expected := range []*string{new("Monthly"), nil} {
			read := selectPortal[nullableTitle](t, compiler, paymentQuery.lookup(t, lookups[i].input), paymentQuery.missingTitle)
			title, found, err := read.Fetch(ctx, backend)
			if err != nil || !found || !reflect.DeepEqual(title.TariffTitle, expected) {
				t.Fatalf("outer-joined title nullability differs for row %d: %v", i, err)
			}
		}
	})
	t.Run("LINQ-BILLING-PG-001-S02", func(t *testing.T) {
		for i := 3; i < len(lookups); i++ {
			t.Run(lookups[i].name, func(t *testing.T) { comparePayment(t, i) })
		}
	})

	comparePage := func(t *testing.T, index int) {
		t.Helper()
		page := pages[index]
		selection := billingCheckoutPlan(t, compiler, payments, page.input)
		before := tracer.position()
		goef, err := selection.List(ctx, backend)
		if err != nil {
			t.Fatalf("GoEF checkout page: %v", err)
		}
		native := nativeBillingCheckouts(t, ctx, fixture.observer, page.input)
		if len(goef) != len(native) || !reflect.DeepEqual(goef, ef.Checkouts[index]) ||
			(len(goef) != 0 && !reflect.DeepEqual(goef, native)) {
			t.Fatalf("checkout pages differ: GoEF %v, EF Core %v, pgx %v", goef, ef.Checkouts[index], native)
		}
		assertBillingCheckoutIDs(t, goef, page.ids)
		command := tracer.selectSince(t, before, `SELECT t0."Id", t0."ProviderPaymentId" FROM`, ` INNER JOIN `,
			`ON t0."TeamId" = t1."TeamId"`, `t1."Status" = $1 AND t1."BillingMode" <> $2 AND t1."ValidUntil" < $3 AND t0."Status" = $4`,
			` ORDER BY t0."Id" ASC LIMIT $`)
		assertBillingCheckoutSQL(t, page.input, command, ef.Commands[len(lookups)+index])
	}
	t.Run("LINQ-BILLING-PG-001-S03", func(t *testing.T) {
		for _, i := range []int{3, 5} {
			t.Run(pages[i].name, func(t *testing.T) { comparePage(t, i) })
		}
	})
	t.Run("LINQ-BILLING-PG-001-S04", func(t *testing.T) {
		for _, i := range []int{0, 1, 2, 4} {
			t.Run(pages[i].name, func(t *testing.T) { comparePage(t, i) })
		}
	})
}

func runBillingEF(t *testing.T, ctx context.Context, schema string, input billingReferenceInput) billingReferenceResult {
	t.Helper()
	dll := os.Getenv("GOEF_BILLING_EF_DLL")
	if !filepath.IsAbs(dll) {
		t.Fatal("supply the built EF Core comparator with portal_postgres.py --ef-dll")
	}
	request, err := json.Marshal(input)
	if err != nil {
		t.Fatal("could not encode the EF Core comparison request")
	}
	cmd := exec.CommandContext(ctx, "dotnet", dll, schema)
	cmd.Stdin = bytes.NewReader(request)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("EF Core comparator failed (%v)", err)
	}
	var result billingReferenceResult
	decoder := json.NewDecoder(bytes.NewReader(output))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		t.Fatalf("could not decode the EF Core result (%T)", err)
	}
	if len(result.Payments) != len(input.Payments) || len(result.Checkouts) != len(input.Checkouts) ||
		len(result.Commands) != len(input.Payments)+len(input.Checkouts) {
		t.Fatalf("EF Core did not return one result and SQL command per input: %d payments, %d pages, %d commands",
			len(result.Payments), len(result.Checkouts), len(result.Commands))
	}
	return result
}

func assertBillingPaymentsMatch(t *testing.T, goef, native, ef *billingPaymentSnapshot) {
	t.Helper()
	if !reflect.DeepEqual(goef, native) || !reflect.DeepEqual(goef, ef) {
		t.Fatalf("payment projections differ: GoEF %+v, EF Core %+v, pgx %+v", goef, ef, native)
	}
}

func assertBillingPaymentSQL(t *testing.T, lookup billingPaymentLookup, command portalCommand, ef billingEFCommand) {
	t.Helper()
	if ef.ParameterCount != len(command.args) || !strings.Contains(ef.SQL, "INNER JOIN ") ||
		!strings.Contains(ef.SQL, "LEFT JOIN ") || !strings.Contains(ef.SQL, "COALESCE(") {
		t.Fatal("EF Core did not execute a parameterized outer join with SQL COALESCE")
	}
	wantFragments := []string{`"Id" = `}
	switch {
	case lookup.TeamID != "":
		wantFragments = []string{`"TeamId" = `, `"Id" = `}
		if len(command.args) != 2 || !portalUUIDArgument(command.args[0], mustPortalUUID(t, lookup.TeamID)) ||
			!portalUUIDArgument(command.args[1], mustPortalUUID(t, lookup.ID)) ||
			!strings.Contains(command.sql, `WHERE t0."TeamId" = $1 AND t0."Id" = $2`) {
			t.Fatal("the team and payment UUID filters were not bound in SQL order")
		}
	case lookup.ProviderID != "":
		wantFragments = []string{`"ProviderPaymentId" = `}
		if len(command.args) != 1 || command.args[0] != lookup.ProviderID ||
			!strings.Contains(command.sql, `WHERE t0."ProviderPaymentId" = $1`) {
			t.Fatal("the provider payment identifier was not bound")
		}
	default:
		if len(command.args) != 1 || !portalUUIDArgument(command.args[0], mustPortalUUID(t, lookup.ID)) ||
			!strings.Contains(command.sql, `WHERE t0."Id" = $1`) {
			t.Fatal("the payment UUID was not bound")
		}
	}
	for _, fragment := range wantFragments {
		if !strings.Contains(ef.SQL, fragment+"@") {
			t.Fatalf("EF Core command omitted parameterized %s", fragment)
		}
	}
}

func assertBillingCheckoutSQL(t *testing.T, page billingCheckoutPage, command portalCommand, ef billingEFCommand) {
	t.Helper()
	wantCount, wantLimit := 5, " LIMIT $5"
	if page.After != nil {
		wantCount, wantLimit = 6, " LIMIT $6"
	}
	if len(command.args) != wantCount || !strings.HasSuffix(command.sql, wantLimit) || command.args[0] != "Trial" ||
		command.args[1] != "Complimentary" || command.args[2] != page.Cutoff || command.args[3] != "Pending" ||
		command.args[wantCount-1] != int64(page.Limit) {
		t.Fatal("GoEF did not bind the expiry predicates and limit in SQL order")
	}
	if page.After == nil {
		if strings.Contains(command.sql, `t0."Id" > `) {
			t.Fatal("GoEF emitted a cursor predicate for the first page")
		}
	} else if !strings.Contains(command.sql, `t0."Id" > $5`) ||
		!portalUUIDArgument(command.args[4], mustPortalUUID(t, *page.After)) || strings.Contains(command.sql, *page.After) {
		t.Fatal("GoEF did not bind the exclusive native UUID cursor")
	}
	wantEFParameters := 2
	if page.After != nil {
		wantEFParameters++
	}
	if ef.ParameterCount != wantEFParameters || !strings.Contains(ef.SQL, `"ValidUntil" < @`) ||
		!strings.Contains(ef.SQL, `"BillingMode" <> 'Complimentary'`) || !strings.Contains(ef.SQL, `"Status" = 'Trial'`) ||
		!strings.Contains(ef.SQL, `"Status" = 'Pending'`) || !strings.Contains(ef.SQL, "ORDER BY ") || !strings.Contains(ef.SQL, "LIMIT @") ||
		strings.Contains(ef.SQL, `"Id" > @`) != (page.After != nil) {
		t.Fatal("EF Core did not execute the filtered, ordered SQL page with the expected bindings")
	}
}
