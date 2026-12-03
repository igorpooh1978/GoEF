package postgres_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/providers/postgres"
	"github.com/igorpooh1978/GoEF/transaction"
)

type portalTariff struct {
	Code       string
	PriceMinor int64
	Currency   string
}

type portalPrice struct {
	Minor    int64
	Currency string
}

type portalPlan struct {
	ID                model.UUID `goef:"column=Id"`
	Code              string
	ProviderPackage   string
	MonthlyPriceMinor *int64
	Currency          string
	IsActive          bool
}

type portalPlanListItem struct {
	Code     string
	Package  string
	Price    *int64
	Currency string
}

type portalActivePlan struct {
	ID      model.UUID
	Package string
}

type portalSubscription struct {
	ID         model.UUID `goef:"column=Id"`
	TeamID     model.UUID `goef:"column=TeamId"`
	PlanID     model.UUID `goef:"column=PlanId"`
	Status     string
	ValidUntil time.Time
}

type portalSubscriptionWithPlan struct {
	SubscriptionID model.UUID
	Status         string
	Until          time.Time
	PlanCode       string
	Package        string
}

type portalAudit struct {
	ID          model.UUID `goef:"column=Id"`
	Action      string
	DetailsJSON *json.RawMessage `goef:"column=DetailsJson"`
	ActorID     *model.UUID      `goef:"column=ActorUserId"`
}

func TestPortalPostgresQueryable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	fixture := openPortalFixture(t, ctx)
	tracer := new(portalTracer)
	config, err := pgxpool.ParseConfig("")
	if err != nil {
		t.Fatal("could not configure the isolated portal pool")
	}
	config.ConnConfig = fixture.config.Copy()
	config.ConnConfig.Tracer = tracer
	config.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("could not open the isolated portal pool")
	}
	t.Cleanup(pool.Close)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error("could not close the portal database/sql wrapper")
		}
	})
	backend, err := postgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	compiler := postgres.Compiler{Schema: fixture.schema}

	tariffs := portalTable[portalTariff](t, "billing_tariffs")
	tariffCode := queryable.Field[portalTariff, string](tariffs, "Code")
	tariffPrice := queryable.Field[portalTariff, int64](tariffs, "PriceMinor")
	tariffCurrency := queryable.Field[portalTariff, string](tariffs, "Currency")
	plans := portalTable[portalPlan](t, "subscription_plans")
	planID := queryable.Field[portalPlan, model.UUID](plans, "ID")
	planCode := queryable.Field[portalPlan, string](plans, "Code")
	planPackage := queryable.Field[portalPlan, string](plans, "ProviderPackage")
	planPrice := queryable.Field[portalPlan, *int64](plans, "MonthlyPriceMinor")
	planCurrency := queryable.Field[portalPlan, string](plans, "Currency")
	planActive := queryable.Field[portalPlan, bool](plans, "IsActive")

	t.Run("LINQ-PORTAL-PG-001-S01", func(t *testing.T) {
		for _, code := range []string{"month", "year", "absent's plan"} {
			before := tracer.position()
			query := queryable.From(tariffs).Where(queryable.Equal(tariffCode, code))
			selectPrice := selectPortal[portalPrice](t, compiler, query,
				queryable.Project(tariffPrice, "Minor"), queryable.Project(tariffCurrency, "Currency"))
			var want portalPrice
			nativeErr := fixture.observer.QueryRow(ctx, portalTariffSQL, code).Scan(&want.Minor, &want.Currency)
			foundNative := nativeErr == nil
			if nativeErr != nil && !errors.Is(nativeErr, pgx.ErrNoRows) {
				t.Fatal("native tariff projection failed")
			}
			got, found, err := selectPrice.Fetch(ctx, backend)
			if err != nil || found != foundNative || got != want {
				t.Fatalf("typed tariff differs from direct pgx: got %+v, found %t, err %v", got, found, err)
			}
			if code == "month" && got != (portalPrice{Minor: portalExactPrice, Currency: "RUB"}) {
				t.Fatal("exact tariff amount or currency was lost")
			}
			command := tracer.selectSince(t, before, `SELECT t0."PriceMinor", t0."Currency" FROM `, ` WHERE t0."Code" = $1`)
			if !slices.Equal(command.args, []any{code}) || strings.Contains(command.sql, "'") {
				t.Fatal("tariff code was not delivered as a separate bind argument")
			}
		}
	})

	t.Run("LINQ-PORTAL-PG-001-S02", func(t *testing.T) {
		query := queryable.From(plans).Where(queryable.Equal(planActive, true)).OrderBy(queryable.Asc(planCode))
		selectPlans := selectPortal[portalPlanListItem](t, compiler, query,
			queryable.Project(planCode, "Code"), queryable.Project(planPackage, "Package"),
			queryable.Project(planPrice, "Price"), queryable.Project(planCurrency, "Currency"))
		rows, err := fixture.observer.Query(ctx, portalPlansSQL, true)
		if err != nil {
			t.Fatal("native active plan list failed")
		}
		want, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (portalPlanListItem, error) {
			var item portalPlanListItem
			err := row.Scan(&item.Code, &item.Package, &item.Price, &item.Currency)
			return item, err
		})
		if err != nil {
			t.Fatal("native active plan materialization failed")
		}
		before := tracer.position()
		got, err := selectPlans.List(ctx, backend)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("typed active plans differ from direct pgx: got %d plans, err %v", len(got), err)
		}
		if len(got) != 3 || got[0].Code != "alpha" || got[0].Price == nil || *got[0].Price != portalExactPrice ||
			got[1].Code != "free" || got[1].Price == nil || *got[1].Price != 0 || got[2].Code != "zeta" || got[2].Price != nil {
			t.Fatal("the active plan order, integer precision or SQL NULL differs")
		}
		command := tracer.selectSince(t, before, ` WHERE t0."IsActive" = $1 ORDER BY t0."Code" ASC`)
		if !slices.Equal(command.args, []any{true}) {
			t.Fatal("the active plan predicate was not bound")
		}

		for _, code := range []string{"alpha", "inactive"} {
			query := queryable.From(plans).Where(queryable.Equal(planCode, code)).Where(queryable.Equal(planActive, true))
			selectActive := selectPortal[portalActivePlan](t, compiler, query, queryable.Project(planID, "ID"), queryable.Project(planPackage, "Package"))
			var id pgtype.UUID
			var pack string
			nativeErr := fixture.observer.QueryRow(ctx, portalActivePlanSQL, code, true).Scan(&id, &pack)
			if nativeErr != nil && !errors.Is(nativeErr, pgx.ErrNoRows) {
				t.Fatal("native active-plan lookup failed")
			}
			before := tracer.position()
			got, found, err := selectActive.Fetch(ctx, backend)
			if err != nil || found != (nativeErr == nil) || got != (portalActivePlan{ID: model.UUID(id.Bytes), Package: pack}) {
				t.Fatalf("typed active-plan lookup differs from direct pgx: found %t, err %v", found, err)
			}
			command := tracer.selectSince(t, before, ` WHERE t0."Code" = $1 AND t0."IsActive" = $2`)
			if !slices.Equal(command.args, []any{code, true}) {
				t.Fatal("the conjunctive filters were not bound in SQL order")
			}
		}
	})

	subscriptions := portalTable[portalSubscription](t, "team_subscriptions")
	subID := queryable.Field[portalSubscription, model.UUID](subscriptions, "ID")
	subTeam := queryable.Field[portalSubscription, model.UUID](subscriptions, "TeamID")
	subPlan := queryable.Field[portalSubscription, model.UUID](subscriptions, "PlanID")
	subStatus := queryable.Field[portalSubscription, string](subscriptions, "Status")
	subUntil := queryable.Field[portalSubscription, time.Time](subscriptions, "ValidUntil")
	selectSubscription := func(t *testing.T, team string) queryable.Selection[portalSubscriptionWithPlan] {
		t.Helper()
		query := queryable.InnerJoin(queryable.From(subscriptions), subPlan, planID).
			Where(queryable.Equal(subTeam, mustPortalUUID(t, team)))
		return selectPortal[portalSubscriptionWithPlan](t, compiler, query,
			queryable.Project(subID, "SubscriptionID"), queryable.Project(subStatus, "Status"),
			queryable.Project(subUntil, "Until"), queryable.Project(planPackage, "Package"), queryable.Project(planCode, "PlanCode"))
	}
	t.Run("LINQ-PORTAL-PG-001-S03", func(t *testing.T) {
		for _, team := range []string{portalTeamA, portalTeamB} {
			var want portalSubscriptionWithPlan
			var nativeID pgtype.UUID
			err := fixture.observer.QueryRow(ctx, portalSubscriptionSQL, team).
				Scan(&nativeID, &want.Status, &want.Until, &want.Package, &want.PlanCode)
			if err != nil || !nativeID.Valid {
				t.Fatal("native subscription join did not return a UUID subscription")
			}
			want.SubscriptionID = model.UUID(nativeID.Bytes)
			selection := selectSubscription(t, team)
			before := tracer.position()
			got, found, err := selection.Fetch(ctx, backend)
			if err != nil || !found || got.SubscriptionID != want.SubscriptionID || got.Status != want.Status ||
				!got.Until.Equal(want.Until) || got.Package != want.Package || got.PlanCode != want.PlanCode {
				t.Fatalf("typed subscription join differs from direct pgx: found %t, err %v", found, err)
			}
			if got.SubscriptionID[6]>>4 != 7 || got.SubscriptionID[8]>>6 != 2 {
				t.Fatal("projected native UUID did not preserve version and variant bits")
			}
			command := tracer.selectSince(t, before, `SELECT t0."Id", t0."Status", t0."ValidUntil", t1."ProviderPackage", t1."Code" FROM `,
				` INNER JOIN `, ` ON t0."PlanId" = t1."Id" WHERE t0."TeamId" = $1`)
			if len(command.args) != 1 || strings.Contains(command.sql, team) || !portalUUIDArgument(command.args[0], mustPortalUUID(t, team)) {
				t.Fatal("the team UUID was not supplied as a bind argument")
			}
		}
	})

	verifyPortalJSON(t, ctx, fixture, compiler, backend, pool)
	verifyPortalTransactions(t, ctx, fixture, pool, tracer, selectSubscription)
}

func portalTable[Row any](t *testing.T, name string) queryable.Source[Row] {
	t.Helper()
	mapping, err := model.Map(model.Struct[Row](name, nil))
	if err != nil {
		t.Fatal(err)
	}
	return queryable.Table[Row](mapping.Entities()[0])
}

func selectPortal[Row any](t *testing.T, compiler postgres.Compiler, query queryable.Query, fields ...queryable.Projection) queryable.Selection[Row] {
	t.Helper()
	selection, err := queryable.Select[Row](compiler, query, fields...)
	if err != nil {
		t.Fatal(err)
	}
	return selection
}

func mustPortalUUID(t *testing.T, text string) model.UUID {
	t.Helper()
	id, err := model.ParseUUID(text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func portalUUIDArgument(value any, want model.UUID) bool {
	switch id := value.(type) {
	case pgtype.UUID:
		return id.Valid && id.Bytes == [16]byte(want)
	case model.UUID:
		return id == want
	case string:
		return id == want.String()
	case [16]byte:
		return id == [16]byte(want)
	default:
		return false
	}
}

func verifyPortalJSON(t *testing.T, ctx context.Context, fixture portalFixture, compiler postgres.Compiler, backend *postgres.Backend, pool *pgxpool.Pool) {
	t.Helper()
	t.Run("LINQ-PORTAL-PG-001-S06", func(t *testing.T) {
		const action = "PORTAL_JSON_PROBE"
		audits := portalTable[portalAudit](t, "audit_log")
		id := queryable.Field[portalAudit, model.UUID](audits, "ID")
		auditAction := queryable.Field[portalAudit, string](audits, "Action")
		details := queryable.Field[portalAudit, *json.RawMessage](audits, "DetailsJSON")
		actorID := queryable.Field[portalAudit, *model.UUID](audits, "ActorID")
		query := queryable.From(audits).Where(queryable.Equal(auditAction, action)).OrderBy(queryable.Asc(id))
		selection := selectPortal[portalAudit](t, compiler, query,
			queryable.Project(id, "ID"), queryable.Project(details, "DetailsJSON"), queryable.Project(actorID, "ActorID"))
		values := []struct {
			id    string
			json  any
			actor any
		}{
			{"018f1000-0000-7000-8000-000000000070", nil, nil},
			{"018f1000-0000-7000-8000-000000000071", json.RawMessage(`null`), portalTeamA},
			{"018f1000-0000-7000-8000-000000000072", json.RawMessage(`{}`), nil},
			{"018f1000-0000-7000-8000-000000000073", json.RawMessage(`[]`), nil},
			{"018f1000-0000-7000-8000-000000000074", json.RawMessage(`{"minor":9007199254740993}`), nil},
		}
		for _, row := range values {
			portalExec(t, ctx, fixture.observer, `INSERT INTO audit_log ("Id", "Timestamp", "EntityType", "Action", "DetailsJson", "ActorUserId")
				VALUES ($1, $2, 'TeamSubscription', $3, $4, $5)`, row.id, portalBefore, action, row.json, row.actor)
		}
		rows, err := fixture.observer.Query(ctx,
			`SELECT "Id", "DetailsJson", "ActorUserId" FROM audit_log WHERE "Action" = $1 ORDER BY "Id"`, action)
		if err != nil {
			t.Fatal("native audit JSONB query failed")
		}
		want, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (portalAudit, error) {
			var audit portalAudit
			var id, actor pgtype.UUID
			var raw []byte
			if err := row.Scan(&id, &raw, &actor); err != nil {
				return audit, err
			}
			audit.ID = model.UUID(id.Bytes)
			if actor.Valid {
				audit.ActorID = new(model.UUID(actor.Bytes))
			}
			if raw != nil {
				audit.DetailsJSON = new(json.RawMessage(raw))
			}
			return audit, nil
		})
		if err != nil {
			t.Fatal("native audit JSONB projection failed")
		}
		got, err := selection.List(ctx, backend)
		if err != nil || len(got) != len(values) || !reflect.DeepEqual(got, want) {
			t.Fatalf("typed nullable JSONB projection differs from direct pgx: got %d rows, err %v", len(got), err)
		}
		tx, err := postgres.BeginTx(ctx, pool, sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := tx.Close(); err != nil {
				t.Error(err)
			}
		})
		inTx, err := selection.ListTx(ctx, tx)
		if err != nil || !reflect.DeepEqual(inTx, want) {
			t.Fatalf("native transaction changed nullable JSONB or UUID values: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got[0].DetailsJSON != nil || string(*got[1].DetailsJSON) != "null" || string(*got[2].DetailsJSON) != "{}" ||
			string(*got[3].DetailsJSON) != "[]" || !bytes.Contains(*got[4].DetailsJSON, []byte("9007199254740993")) {
			t.Fatal("SQL NULL, JSON null, empty JSON containers or exact JSON numbers were changed")
		}
	})
}

func verifyPortalTransactions(t *testing.T, ctx context.Context, fixture portalFixture, pool *pgxpool.Pool, tracer *portalTracer,
	selectSubscription func(*testing.T, string) queryable.Selection[portalSubscriptionWithPlan],
) {
	t.Helper()
	for _, example := range []struct {
		name, team, sub, provider string
		commit                    bool
	}{
		{"LINQ-PORTAL-PG-001-S05", portalTeamB, portalSubB, portalMissingProvider, false},
		{"LINQ-PORTAL-PG-001-S04", portalTeamA, portalSubA, portalProviderA, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			tx, err := postgres.BeginTx(ctx, pool, sql.TxOptions{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := tx.Close(); err != nil {
					t.Errorf("portal transaction cleanup: %v", err)
				}
			})
			team := mustPortalUUID(t, example.team)
			var id pgtype.UUID
			if err := tx.Scan(ctx, portalLockSQL, []any{team}, &id); err != nil || !id.Valid {
				t.Fatalf("lock subscription: %v", err)
			}
			selection := selectSubscription(t, example.team)
			until := portalBefore.AddDate(0, 1, 0)
			before := tracer.position()
			result, err := tx.Exec(ctx, portalExtendSQL, model.UUID(id.Bytes), until, portalBefore)
			if err != nil {
				t.Fatal(err)
			}
			if count, err := result.RowsAffected(); err != nil || count != 1 {
				t.Fatalf("subscription update affected %d rows: %v", count, err)
			}
			write := tracer.singleSince(t, before)
			assertPortalSettlement(t, ctx, fixture.observer, example.team, portalBefore, false)
			before = tracer.position()
			got, found, err := selection.FetchTx(ctx, tx)
			read := tracer.selectSince(t, before, ` INNER JOIN `, ` WHERE `)
			if err != nil || !found || got.SubscriptionID != model.UUID(id.Bytes) || got.Status != "Active" || !got.Until.Equal(until) || write.pid == 0 || read.pid != write.pid {
				t.Fatalf("typed joined read did not see its pending subscription write on the same backend: %v", err)
			}
			payload := json.RawMessage(`{"source":"PaymentFuture","minor":9007199254740993}`)
			if _, err := tx.Exec(ctx, portalAuditSQL, mustPortalUUID(t, portalAuditID), team, got.SubscriptionID, portalBefore, payload, nil); err != nil {
				t.Fatal(err)
			}
			before = tracer.position()
			_, err = tx.Exec(ctx, portalOutboxSQL, mustPortalUUID(t, portalOutboxID), team, mustPortalUUID(t, example.provider),
				got.SubscriptionID, "typed-settlement", portalBefore)
			outbox := tracer.singleSince(t, before)
			if example.commit {
				if err != nil || outbox.pid != write.pid {
					t.Fatalf("outbox insertion failed on the transaction connection: %v", err)
				}
				assertPortalSettlement(t, ctx, fixture.observer, example.team, portalBefore, false)
				if err := tx.Commit(); err != nil || tx.State() != transaction.StateCommitted {
					t.Fatalf("portal settlement commit: %v, %s", err, tx.State())
				}
				assertPortalSettlement(t, ctx, fixture.observer, example.team, until, true)
				var observedPayload []byte
				if err := fixture.observer.QueryRow(ctx, `SELECT "DetailsJson" FROM audit_log WHERE "Id" = $1`, portalAuditID).Scan(&observedPayload); err != nil ||
					!bytes.Contains(observedPayload, []byte("9007199254740993")) {
					t.Fatal("the committed JSONB audit did not preserve the exact number")
				}
				return
			}
			if err == nil || outbox.code != "23503" || outbox.pid != write.pid {
				t.Fatal("the PostgreSQL outbox foreign key did not reject the write on the transaction connection")
			}
			if err := tx.Rollback(); err != nil || tx.State() != transaction.StateRolledBack {
				t.Fatalf("portal settlement rollback: %v, %s", err, tx.State())
			}
			assertPortalSettlement(t, ctx, fixture.observer, example.team, portalBefore, false)
		})
	}

	t.Run("LINQ-PORTAL-PG-001-S07", func(t *testing.T) {
		native, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := native.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
				t.Errorf("borrowed portal transaction cleanup: %v", err)
			}
		}()
		until := portalBefore.AddDate(0, 1, 0)
		if _, err := native.Exec(ctx, portalExtendSQL, portalSubB, until, portalBefore); err != nil {
			t.Fatalf("native subscription update: %v", err)
		}
		coordinator, err := postgres.NewExternal(native)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = coordinator.Close() }()
		participant, err := coordinator.Enlist()
		if err != nil {
			t.Fatal(err)
		}
		selection := selectSubscription(t, portalTeamB)
		got, err := selection.ListTx(ctx, participant)
		if err != nil || len(got) != 1 || got[0].Status != "Active" || !got[0].Until.Equal(until) {
			t.Fatalf("typed participant could not read native pending write: %v", err)
		}
		if err := coordinator.Close(); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := native.QueryRow(ctx, `SELECT "Status" FROM team_subscriptions WHERE "Id" = $1`, portalSubB).Scan(&status); err != nil || status != "Active" {
			t.Fatal("detaching the typed participant disrupted the caller-owned pgx transaction")
		}
		if err := native.Rollback(ctx); err != nil {
			t.Fatalf("native caller rollback: %v", err)
		}
		assertPortalSettlement(t, ctx, fixture.observer, portalTeamB, portalBefore, false)
	})
}

type portalTraceKey struct{}

type portalCommand struct {
	sql, code string
	args      []any
	pid       uint32
}

type portalTracer struct {
	mu       sync.Mutex
	commands []portalCommand
}

func (trace *portalTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	position := len(trace.commands)
	args := data.Args
	// The pgx database/sql bridge prepends a result-format option before the
	// bind values. TraceQueryStart runs before pgx consumes that option.
	if len(args) > 0 {
		if _, ok := args[0].(pgx.QueryResultFormatsByOID); ok {
			args = args[1:]
		}
	}
	trace.commands = append(trace.commands, portalCommand{sql: data.SQL, args: slices.Clone(args), pid: conn.PgConn().PID()})
	return context.WithValue(ctx, portalTraceKey{}, position)
}

func (trace *portalTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	var pgErr *pgconn.PgError
	if !errors.As(data.Err, &pgErr) {
		return
	}
	position, ok := ctx.Value(portalTraceKey{}).(int)
	if ok {
		trace.mu.Lock()
		defer trace.mu.Unlock()
		trace.commands[position].code = pgErr.Code
	}
}

func (trace *portalTracer) position() int {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	return len(trace.commands)
}

func (trace *portalTracer) singleSince(t *testing.T, previous int) portalCommand {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if len(trace.commands)-previous != 1 {
		t.Fatalf("expected one dispatched SQL command, got %d", len(trace.commands)-previous)
	}
	return trace.commands[previous]
}

func (trace *portalTracer) selectSince(t *testing.T, previous int, required ...string) portalCommand {
	t.Helper()
	command := trace.singleSince(t, previous)
	for _, fragment := range required {
		if !strings.Contains(command.sql, fragment) {
			t.Fatalf("SQL query omitted %q: %s", fragment, command.sql)
		}
	}
	return command
}
