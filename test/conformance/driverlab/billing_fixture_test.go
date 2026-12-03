package driverlab

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
)

const (
	billTeamTable    = "goef_checkout_team"
	billTariffTable  = "goef_checkout_tariff"
	billPaymentTable = "goef_checkout_payment"
	billTrialTable   = "goef_checkout_subscription"
)

type billingTeam struct {
	ID   model.UUID
	Name string
}

type billingTariff struct {
	Code  string
	Title string
}

type billingPayment struct {
	ID                model.UUID
	TeamID            model.UUID
	TariffCode        string
	ProviderPaymentID string
	Status            string
	AmountMinor       int64
	Currency          string
	RRN               *string
}

type billingTrial struct {
	TeamID     model.UUID
	Status     string
	Mode       string
	ValidUntil time.Time
}

type billingFixture struct {
	*scenario
	payments queryable.Source[billingPayment]
	teams    queryable.Source[billingTeam]
	tariffs  queryable.Source[billingTariff]
	trials   queryable.Source[billingTrial]
	pending  [3]model.UUID
	teamsIDs [6]model.UUID
	cutoff   time.Time
}

func TestBillingQueries(t *testing.T) {
	if os.Getenv("GOEF_DRIVERLAB_BILLING_QUERIES") != "1" {
		t.Skip("use the isolated driver runner with --billing-queries")
	}
	name, profile := os.Getenv("GOEF_DRIVERLAB_PROVIDER"), os.Getenv("GOEF_DRIVERLAB_PROFILE")
	open := providers[name]
	if open == nil || profile == "" {
		t.Fatal("billing query requires an isolated provider profile")
	}

	cases := []struct {
		id    string
		check func(*billingFixture)
	}{
		{"LINQ-BILLING-001-S01", checkPaymentLookups},
		{"LINQ-BILLING-001-S02", checkExpiredCheckoutPages},
	}
	for _, tc := range cases {
		var version string
		if t.Run(tc.id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			s := &scenario{t: t, provider: name, fixture: open(t), ctx: ctx}
			s.db.SetMaxOpenConns(2)
			s.writer = s.lease()
			if name != "sqlite" {
				s.verifyMarker(ctx, s.writer.QueryContext)
			}
			tc.check(seedBillingFixture(s))
			version = s.facts[map[string]string{
				"postgres": "engine_version", "sqlite": "engine_version",
				"mysql": "server_version", "sqlserver": "version",
			}[name]]
			if version == "" || s.db.Stats().InUse != 1 {
				t.Fatal("billing fixture did not verify its version or left a query lease borrowed")
			}
		}) {
			report, err := json.Marshal(map[string]string{
				"provider": name, "profile": profile, "engine_version": version,
				"scenario": tc.id, "status": "PASS",
			})
			if err != nil {
				t.Fatal("could not encode billing query evidence")
			}
			fmt.Printf("GOEF_BILLING_QUERIES_RESULT=%s\n", report)
		}
	}
}

func seedBillingFixture(s *scenario) *billingFixture {
	s.t.Helper()
	b := &billingFixture{
		scenario: s,
		payments: queryable.Table[billingPayment](queryableEntity(s.t, model.Struct[billingPayment](
			"Payment", nil, model.ToTable(billPaymentTable),
			model.ColumnName("ID", "id"), model.ColumnName("TeamID", "team_id"),
			model.ColumnName("TariffCode", "tariff_code"), model.ColumnName("ProviderPaymentID", "provider_payment_id"),
			model.ColumnName("Status", "status"), model.ColumnName("AmountMinor", "amount_minor"),
			model.ColumnName("Currency", "currency"), model.ColumnName("RRN", "rrn"),
		))),
		teams: queryable.Table[billingTeam](queryableEntity(s.t, model.Struct[billingTeam](
			"Team", nil, model.ToTable(billTeamTable), model.ColumnName("ID", "id"), model.ColumnName("Name", "name"),
		))),
		tariffs: queryable.Table[billingTariff](queryableEntity(s.t, model.Struct[billingTariff](
			"Tariff", nil, model.ToTable(billTariffTable), model.ColumnName("Code", "code"), model.ColumnName("Title", "title"),
		))),
		trials: queryable.Table[billingTrial](queryableEntity(s.t, model.Struct[billingTrial](
			"Subscription", nil, model.ToTable(billTrialTable), model.ColumnName("TeamID", "team_id"),
			model.ColumnName("Status", "status"), model.ColumnName("Mode", "mode"), model.ColumnName("ValidUntil", "valid_until"),
		))),
		cutoff: time.Date(2026, time.December, 1, 15, 0, 0, 0, time.UTC),
	}
	types := map[string][2]string{
		"postgres":  {"uuid", "timestamptz"},
		"sqlite":    {"TEXT", "DATETIME"},
		"mysql":     {"char(36) CHARACTER SET ascii COLLATE ascii_bin", "datetime(6)"},
		"sqlserver": {"uniqueidentifier", "datetimeoffset(6)"},
	}[s.provider]
	uuidType, timestamp := types[0], types[1]
	b.createTable("CREATE TABLE "+billTeamTable+" (id "+uuidType+" NOT NULL PRIMARY KEY, name VARCHAR(64) NOT NULL)", "DROP TABLE "+billTeamTable)
	b.createTable("CREATE TABLE "+billTariffTable+" (code VARCHAR(64) PRIMARY KEY, title VARCHAR(64) NOT NULL)", "DROP TABLE "+billTariffTable)
	b.createTable("CREATE TABLE "+billPaymentTable+" (id "+uuidType+" NOT NULL PRIMARY KEY, team_id "+uuidType+" NOT NULL, "+
		"tariff_code VARCHAR(64) NOT NULL, provider_payment_id VARCHAR(64) NOT NULL UNIQUE, status VARCHAR(16) NOT NULL, "+
		"amount_minor BIGINT NOT NULL, currency VARCHAR(8) NOT NULL, rrn VARCHAR(20) NULL)", "DROP TABLE "+billPaymentTable)
	b.createTable("CREATE TABLE "+billTrialTable+" (team_id "+uuidType+" NOT NULL PRIMARY KEY, status VARCHAR(16) NOT NULL, "+
		"mode VARCHAR(16) NOT NULL, valid_until "+timestamp+" NOT NULL)", "DROP TABLE "+billTrialTable)
	for i := range b.teamsIDs {
		b.teamsIDs[i] = b.uuid(fmt.Sprintf("018f0cb8-0600-724b-bbbb-%012x", i+1))
		b.insert(billTeamTable, "id, name", b.teamsIDs[i], fmt.Sprintf("Team %d", i+1))
	}
	b.insert(billTariffTable, "code, title", "annual", "Annual plan")
	before := b.cutoff.Add(-time.Hour)
	b.insert(billTrialTable, "team_id, status, mode, valid_until", b.teamsIDs[0], "Trial", "Paid", before)
	b.insert(billTrialTable, "team_id, status, mode, valid_until", b.teamsIDs[1], "Trial", "Complimentary", before)
	b.insert(billTrialTable, "team_id, status, mode, valid_until", b.teamsIDs[2], "Active", "Paid", before)
	b.insert(billTrialTable, "team_id, status, mode, valid_until", b.teamsIDs[3], "Trial", "Paid", b.cutoff)
	b.insert(billTrialTable, "team_id, status, mode, valid_until", b.teamsIDs[4], "Trial", "Paid", b.cutoff.Add(time.Hour))

	// SQL Server's native uniqueidentifier order puts the latter two IDs before
	// the first. Their canonical order follows the timestamp group instead.
	b.pending = [3]model.UUID{
		b.uuid("018f0cb8-0500-724b-bbbb-fffffffffff0"),
		b.uuid("018f0cb8-0501-724b-bbbb-000000000001"),
		b.uuid("018f0cb8-0502-724b-bbbb-000000000000"),
	}
	b.insertPayment(b.pending[2], b.teamsIDs[0], "annual", "pending-three", "Pending", "")
	b.insertPayment(b.pending[0], b.teamsIDs[0], "annual", "provider's pending-one", "Pending", nil)
	b.insertPayment(b.pending[1], b.teamsIDs[0], "retired", "pending-two", "Pending", "R0002")
	b.insertPayment(b.uuid("018f0cb8-0499-724b-bbbb-000000000000"), b.teamsIDs[0],
		"annual", "finished", "Succeeded", nil)
	for i := 1; i < len(b.teamsIDs); i++ {
		b.insertPayment(b.uuid(fmt.Sprintf("018f0cb8-0499-724b-bbbb-%012x", i)), b.teamsIDs[i],
			"annual", fmt.Sprintf("excluded-%d", i), "Pending", nil)
	}
	return b
}

func (b *billingFixture) uuid(text string) model.UUID {
	b.t.Helper()
	id, err := model.ParseUUID(text)
	if err != nil {
		b.t.Fatal("billing fixture UUID is invalid")
	}
	return id
}

func (b *billingFixture) insertPayment(id, team model.UUID, tariff, providerID, status string, rrn any) {
	b.t.Helper()
	b.insert(billPaymentTable, "id, team_id, tariff_code, provider_payment_id, status, amount_minor, currency, rrn",
		id, team, tariff, providerID, status, int64(9007199254740993), "RUB", rrn)
}

func (b *billingFixture) insert(table, columns string, args ...any) {
	b.t.Helper()
	slots := make([]string, len(args))
	for i := range slots {
		slots[i] = b.bind(i + 1)
	}
	b.execRelational("INSERT INTO "+table+" ("+columns+") VALUES ("+strings.Join(slots, ", ")+")", args...)
}

func (b *billingFixture) readFailure(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatalf("native billing query failed (native code %q)", b.code(err))
	}
}
