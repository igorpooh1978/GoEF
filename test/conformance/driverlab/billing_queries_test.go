package driverlab

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
)

type billingPaymentView struct {
	ID                 model.UUID
	TeamName           string
	TariffCode         string
	TariffTitle        string
	MatchedTariffTitle *string
	AmountMinor        int64
	Currency           string
	RRN                *string
}

func checkPaymentLookups(b *billingFixture) {
	payment := b.payments
	id := queryable.Field[billingPayment, model.UUID](payment, "ID")
	teamID := queryable.Field[billingPayment, model.UUID](payment, "TeamID")
	tariffCode := queryable.Field[billingPayment, string](payment, "TariffCode")
	providerID := queryable.Field[billingPayment, string](payment, "ProviderPaymentID")
	tariffTitle := queryable.Field[billingTariff, string](b.tariffs, "Title")
	query := queryable.InnerJoin(queryable.From(payment), teamID, queryable.Field[billingTeam, model.UUID](b.teams, "ID"))
	query = queryable.LeftJoin(query, tariffCode, queryable.Field[billingTariff, string](b.tariffs, "Code"))

	trace := &relationalTrace{Backend: productionBackend(b.scenario)}
	cases := []struct {
		name      string
		filters   []queryable.Predicate
		directSQL string
		args      []any
		bindings  provider.Bindings
		id        model.UUID
		title     string
		found     bool
		hasTariff bool
	}{
		{
			name: "by-team", filters: []queryable.Predicate{queryable.Equal(teamID, b.teamsIDs[0]), queryable.Equal(id, b.pending[0])},
			directSQL: "p.team_id = " + b.bind(1) + " AND p.id = " + b.bind(2),
			args:      []any{b.teamsIDs[0], b.pending[0]},
			bindings:  provider.Bindings{provider.UUID(b.teamsIDs[0]), provider.UUID(b.pending[0])},
			id:        b.pending[0], title: "Annual plan", found: true, hasTariff: true,
		},
		{
			name: "by-id-without-tariff", filters: []queryable.Predicate{queryable.Equal(id, b.pending[1])},
			directSQL: "p.id = " + b.bind(1), args: []any{b.pending[1]},
			bindings: provider.Bindings{provider.UUID(b.pending[1])},
			id:       b.pending[1], title: "retired", found: true,
		},
		{
			name: "by-provider", filters: []queryable.Predicate{queryable.Equal(providerID, "provider's pending-one")},
			directSQL: "p.provider_payment_id = " + b.bind(1), args: []any{"provider's pending-one"},
			bindings: provider.Bindings{provider.Text("provider's pending-one")},
			id:       b.pending[0], title: "Annual plan", found: true, hasTariff: true,
		},
		{
			name: "wrong-team", filters: []queryable.Predicate{queryable.Equal(teamID, b.teamsIDs[1]), queryable.Equal(id, b.pending[0])},
			directSQL: "p.team_id = " + b.bind(1) + " AND p.id = " + b.bind(2),
			args:      []any{b.teamsIDs[1], b.pending[0]},
			bindings:  provider.Bindings{provider.UUID(b.teamsIDs[1]), provider.UUID(b.pending[0])},
		},
	}
	for i, tc := range cases {
		selection, err := queryable.Select[billingPaymentView](relationalCompiler(b.provider), query.Where(tc.filters...),
			queryable.Project(id, "ID"),
			queryable.Project(queryable.Field[billingTeam, string](b.teams, "Name"), "TeamName"),
			queryable.Project(tariffCode, "TariffCode"),
			queryable.CoalesceProject(tariffTitle, tariffCode, "TariffTitle"),
			queryable.Project(tariffTitle, "MatchedTariffTitle"),
			queryable.Project(queryable.Field[billingPayment, int64](payment, "AmountMinor"), "AmountMinor"),
			queryable.Project(queryable.Field[billingPayment, string](payment, "Currency"), "Currency"),
			queryable.Project(queryable.Field[billingPayment, *string](payment, "RRN"), "RRN"))
		if err != nil {
			b.t.Fatalf("%s translation failed: %v", tc.name, err)
		}
		want, wantFound := b.readNativePayment(tc.directSQL, tc.args)
		got, found, err := selection.Fetch(b.ctx, trace)
		if err != nil || found != wantFound || found != tc.found || !reflect.DeepEqual(got, want) {
			b.t.Fatalf("%s typed payment lookup differs from native SQL: %v", tc.name, err)
		}
		if found && (got.ID != tc.id || got.TeamName != "Team 1" || got.TariffTitle != tc.title ||
			(got.MatchedTariffTitle != nil) != tc.hasTariff || got.AmountMinor != 9007199254740993 || got.Currency != "RUB") {
			b.t.Fatalf("%s did not preserve the joined title, fallback, or exact amount", tc.name)
		}

		command := strings.ToUpper(trace.command.SQL)
		if trace.calls != i+1 || len(trace.command.Columns) != 8 ||
			!slices.Equal(trace.bindings, tc.bindings) ||
			!strings.Contains(command, " INNER JOIN ") || !strings.Contains(command, " LEFT JOIN ") ||
			!strings.Contains(command, "COALESCE(") || strings.Contains(command, "PROVIDER'S PENDING-ONE") {
			b.t.Fatalf("%s did not dispatch the expected parameterized joins and projection", tc.name)
		}
	}
}

func (b *billingFixture) readNativePayment(predicate string, args []any) (billingPaymentView, bool) {
	b.t.Helper()
	var result billingPaymentView
	query := "SELECT CAST(p.id AS char(36)), team.name, p.tariff_code, COALESCE(t.title, p.tariff_code), " +
		"t.title, p.amount_minor, p.currency, p.rrn FROM " + billPaymentTable + " p " +
		"INNER JOIN " + billTeamTable + " team ON team.id = p.team_id " +
		"LEFT JOIN " + billTariffTable + " t ON t.code = p.tariff_code WHERE " + predicate
	err := b.writer.QueryRowContext(b.ctx, query, args...).Scan(
		&result.ID, &result.TeamName, &result.TariffCode, &result.TariffTitle,
		&result.MatchedTariffTitle, &result.AmountMinor, &result.Currency, &result.RRN)
	if errors.Is(err, sql.ErrNoRows) {
		return billingPaymentView{}, false
	}
	b.readFailure(err)
	return result, true
}

type expiredCheckoutView struct {
	ID                model.UUID
	ProviderPaymentID string
}

func checkExpiredCheckoutPages(b *billingFixture) {
	paymentID := queryable.Field[billingPayment, model.UUID](b.payments, "ID")
	query := queryable.InnerJoin(queryable.From(b.payments),
		queryable.Field[billingPayment, model.UUID](b.payments, "TeamID"),
		queryable.Field[billingTrial, model.UUID](b.trials, "TeamID")).
		Where(
			queryable.Equal(queryable.Field[billingTrial, string](b.trials, "Status"), "Trial"),
			queryable.NotEqual(queryable.Field[billingTrial, string](b.trials, "Mode"), "Complimentary"),
			queryable.LessThan(queryable.Field[billingTrial, time.Time](b.trials, "ValidUntil"), b.cutoff),
			queryable.Equal(queryable.Field[billingPayment, string](b.payments, "Status"), "Pending"),
		)
	providerPaymentID := queryable.Field[billingPayment, string](b.payments, "ProviderPaymentID")
	trace := &relationalTrace{Backend: productionBackend(b.scenario)}
	gap := b.uuid("018f0cb8-0500-724b-bbbb-fffffffffff1")
	cases := []struct {
		name  string
		after *model.UUID
		limit int
		ids   []model.UUID
	}{
		{"first-two", nil, 2, b.pending[:2]},
		{"after-second", &b.pending[1], 2, b.pending[2:]},
		{"cursor-between-rows", &gap, 1, b.pending[1:2]},
		{"after-last", &b.pending[2], 7, nil},
	}
	for i, tc := range cases {
		page, err := queryable.Select[expiredCheckoutView](relationalCompiler(b.provider),
			queryable.PageAfterUUID(query, paymentID, tc.after, tc.limit),
			queryable.Project(paymentID, "ID"), queryable.Project(providerPaymentID, "ProviderPaymentID"))
		if err != nil {
			b.t.Fatalf("%s translation failed: %v", tc.name, err)
		}
		got, err := page.List(b.ctx, trace)
		want := b.readNativeCheckoutPage(tc.after, tc.limit, true)
		if err != nil || got == nil || !slices.Equal(got, want) || len(got) != len(tc.ids) {
			b.t.Fatalf("%s checkout page differs from native SQL or has the wrong size: %v", tc.name, err)
		}
		for j, row := range got {
			if row.ID != tc.ids[j] {
				b.t.Fatalf("%s did not return the expected IDs in canonical UUID order", tc.name)
			}
		}
		b.checkDispatchedPage(trace, i+1, tc.after, tc.limit)
	}
	if b.provider == "sqlserver" {
		nativeOrder := b.readNativeCheckoutPage(nil, 3, false)
		if len(nativeOrder) != len(b.pending) || nativeOrder[0].ID == b.pending[0] {
			b.t.Fatal("SQL Server control did not distinguish native uniqueidentifier order from canonical UUID order")
		}
	}
}

func (b *billingFixture) checkDispatchedPage(trace *relationalTrace, count int, cursor *model.UUID, limit int) {
	b.t.Helper()
	command := strings.ToUpper(trace.command.SQL)
	bindings := provider.Bindings{
		provider.Text("Trial"), provider.Text("Complimentary"), provider.Timestamp(b.cutoff),
		provider.Text("Pending"),
	}
	if cursor != nil {
		bindings = append(bindings, provider.UUID(*cursor))
	}
	bindings = append(bindings, provider.Integer(limit))
	if trace.calls != count || len(trace.command.Columns) != 2 || !slices.Equal(trace.bindings, bindings) ||
		!strings.Contains(command, " INNER JOIN ") || !strings.Contains(command, " ORDER BY ") ||
		(!strings.Contains(command, " LIMIT ") && !strings.Contains(command, "TOP")) ||
		!strings.Contains(command, " < ") ||
		(!strings.Contains(command, " <> ") && !strings.Contains(command, " != ")) ||
		(cursor != nil) != strings.Contains(command, " > ") || strings.Contains(command, "'COMPLIMENTARY'") {
		b.t.Fatal("checkout query did not push the filters, ordering, and bounded page into a single SQL dispatch")
	}
}

func (b *billingFixture) readNativeCheckoutPage(after *model.UUID, limit int, canonical bool) []expiredCheckoutView {
	b.t.Helper()
	var args []any
	bind := func(value any) string {
		args = append(args, value)
		return b.bind(len(args))
	}
	query := "SELECT "
	if b.provider == "sqlserver" {
		query += "TOP (" + bind(limit) + ") "
	}
	orderKey := "p.id"
	if b.provider == "sqlserver" && canonical {
		orderKey = "LOWER(CONVERT(char(36), p.id)) COLLATE Latin1_General_100_BIN2"
	}
	query += "CAST(p.id AS char(36)), p.provider_payment_id FROM " + billPaymentTable + " p " +
		"INNER JOIN " + billTrialTable + " s ON s.team_id = p.team_id " +
		"WHERE s.status = " + bind("Trial") + " AND s.mode <> " + bind("Complimentary") +
		" AND s.valid_until < " + bind(b.cutoff) + " AND p.status = " + bind("Pending")
	if after != nil {
		value := bind(after.String())
		if b.provider == "sqlserver" && canonical {
			value = "LOWER(CONVERT(char(36), " + value + ")) COLLATE Latin1_General_100_BIN2"
		}
		query += " AND " + orderKey + " > " + value
	}
	query += " ORDER BY " + orderKey
	if b.provider != "sqlserver" {
		query += " LIMIT " + bind(limit)
	}
	rows, err := b.writer.QueryContext(b.ctx, query, args...)
	b.readFailure(err)
	defer rows.Close()
	var result []expiredCheckoutView
	for rows.Next() {
		var row expiredCheckoutView
		b.readFailure(rows.Scan(&row.ID, &row.ProviderPaymentID))
		result = append(result, row)
	}
	b.readFailure(rows.Err())
	return result
}
