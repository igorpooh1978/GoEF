package postgres_test

import (
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/providers/postgres"
)

type billingPaymentRow struct {
	ID                model.UUID `goef:"column=Id"`
	TeamID            model.UUID `goef:"column=TeamId"`
	ActorID           model.UUID `goef:"column=CreatedByUserId"`
	TariffCode        string
	ProviderID        string `goef:"column=ProviderPaymentId"`
	Status            string
	Currency          string
	AmountMinor       int64
	PeriodMonths      int32
	ConfirmationURL   *string `goef:"column=ConfirmationUrl"`
	RRN               *string `goef:"column=Rrn"`
	CreatedAt         time.Time
	AppliedAt         *time.Time
	RefundedAt        *time.Time
	AppliedPeriodFrom *time.Time
	AppliedPeriodTo   *time.Time
}

type billingTeamRow struct {
	ID   model.UUID `goef:"column=Id"`
	Name string
}

type billingSubscriptionRow struct {
	TeamID      model.UUID `goef:"column=TeamId"`
	Status      string
	BillingMode string
	ValidUntil  time.Time
}

type billingTariffRow struct {
	Code  string
	Title string
}

type billingPaymentQuery struct {
	shape        queryable.Query
	projections  []queryable.Projection
	missingTitle queryable.Projection
	id           queryable.Column[billingPaymentRow, model.UUID]
	teamID       queryable.Column[billingPaymentRow, model.UUID]
	providerID   queryable.Column[billingPaymentRow, string]
}

func buildBillingPaymentQuery(t *testing.T, payments queryable.Source[billingPaymentRow]) billingPaymentQuery {
	t.Helper()
	teams := portalTable[billingTeamRow](t, "teams")
	tariffs := portalTable[billingTariffRow](t, "billing_tariffs")
	id := queryable.Field[billingPaymentRow, model.UUID](payments, "ID")
	teamID := queryable.Field[billingPaymentRow, model.UUID](payments, "TeamID")
	providerID := queryable.Field[billingPaymentRow, string](payments, "ProviderID")
	tariffCode := queryable.Field[billingPaymentRow, string](payments, "TariffCode")
	tariffTitle := queryable.Field[billingTariffRow, string](tariffs, "Title")
	shape := queryable.InnerJoin(queryable.From(payments), teamID, queryable.Field[billingTeamRow, model.UUID](teams, "ID"))
	shape = queryable.LeftJoin(shape, tariffCode, queryable.Field[billingTariffRow, string](tariffs, "Code"))
	return billingPaymentQuery{
		shape: shape,
		id:    id, teamID: teamID, providerID: providerID,
		missingTitle: queryable.Project(tariffTitle, "TariffTitle"),
		projections: []queryable.Projection{
			queryable.Project(id, "ID"),
			queryable.Project(teamID, "TeamID"),
			billingProject[model.UUID](payments, "ActorID"),
			queryable.Project(tariffCode, "TariffCode"),
			queryable.CoalesceProject(tariffTitle, tariffCode, "TariffTitle"),
			queryable.Project(queryable.Field[billingTeamRow, string](teams, "Name"), "TeamName"),
			queryable.Project(providerID, "ProviderID"),
			billingProject[string](payments, "Status"),
			billingProject[string](payments, "Currency"),
			billingProject[int64](payments, "AmountMinor"),
			billingProject[int32](payments, "PeriodMonths"),
			billingProject[*string](payments, "ConfirmationURL"),
			billingProject[*string](payments, "RRN"),
			billingProject[time.Time](payments, "CreatedAt"),
			billingProject[*time.Time](payments, "AppliedAt"),
			billingProject[*time.Time](payments, "RefundedAt"),
			billingProject[*time.Time](payments, "AppliedPeriodFrom"),
			billingProject[*time.Time](payments, "AppliedPeriodTo"),
		},
	}
}

func billingProject[Value, Row any](source queryable.Source[Row], field string) queryable.Projection {
	return queryable.Project(queryable.Field[Row, Value](source, field), field)
}

func (q billingPaymentQuery) lookup(t *testing.T, lookup billingPaymentLookup) queryable.Query {
	t.Helper()
	switch {
	case lookup.TeamID != "":
		return q.shape.Where(queryable.Equal(q.teamID, mustPortalUUID(t, lookup.TeamID)),
			queryable.Equal(q.id, mustPortalUUID(t, lookup.ID)))
	case lookup.ProviderID != "":
		return q.shape.Where(queryable.Equal(q.providerID, lookup.ProviderID))
	default:
		return q.shape.Where(queryable.Equal(q.id, mustPortalUUID(t, lookup.ID)))
	}
}

func billingCheckoutPlan(t *testing.T, compiler postgres.Compiler, payments queryable.Source[billingPaymentRow], page billingCheckoutPage) queryable.Selection[billingCheckoutSnapshot] {
	t.Helper()
	subscriptions := portalTable[billingSubscriptionRow](t, "team_subscriptions")
	payID := queryable.Field[billingPaymentRow, model.UUID](payments, "ID")
	payTeamID := queryable.Field[billingPaymentRow, model.UUID](payments, "TeamID")
	subTeamID := queryable.Field[billingSubscriptionRow, model.UUID](subscriptions, "TeamID")
	subStatus := queryable.Field[billingSubscriptionRow, string](subscriptions, "Status")
	subMode := queryable.Field[billingSubscriptionRow, string](subscriptions, "BillingMode")
	subUntil := queryable.Field[billingSubscriptionRow, time.Time](subscriptions, "ValidUntil")
	payStatus := queryable.Field[billingPaymentRow, string](payments, "Status")
	var after *model.UUID
	if page.After != nil {
		after = new(mustPortalUUID(t, *page.After))
	}
	query := queryable.InnerJoin(queryable.From(payments), payTeamID, subTeamID).
		Where(queryable.Equal(subStatus, "Trial"), queryable.NotEqual(subMode, "Complimentary"),
			queryable.LessThan(subUntil, page.Cutoff), queryable.Equal(payStatus, "Pending"))
	query = queryable.PageAfterUUID(query, payID, after, page.Limit)
	return selectPortal[billingCheckoutSnapshot](t, compiler, query, queryable.Project(payID, "ID"), billingProject[string](payments, "ProviderID"))
}
