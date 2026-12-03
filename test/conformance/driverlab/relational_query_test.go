package driverlab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
	"github.com/igorpooh1978/GoEF/providers/mysql"
	"github.com/igorpooh1978/GoEF/providers/postgres"
	"github.com/igorpooh1978/GoEF/providers/sqlite"
	"github.com/igorpooh1978/GoEF/providers/sqlserver"
	"github.com/igorpooh1978/GoEF/transaction"
)

const scopeKey = "team's scope"

type relationalSubscription struct {
	ID     int64
	PlanID int64
	Scope  string
	Active int64
}

type relationalPlan struct {
	ID    int64
	Code  string
	Price *int64
}

type relationalProjection struct {
	SubscriptionID int64
	Code           string
	Price          *int64
}

func TestRelationalQueryable(t *testing.T) {
	if os.Getenv("GOEF_DRIVERLAB_RELATIONAL_QUERY") != "1" {
		t.Skip("use the isolated driver runner with --relational-query")
	}
	name, profile := os.Getenv("GOEF_DRIVERLAB_PROVIDER"), os.Getenv("GOEF_DRIVERLAB_PROFILE")
	open := providers[name]
	if open == nil || profile == "" {
		t.Fatal("relational read requires an isolated provider profile")
	}

	cases := []struct {
		id    string
		check func(*scenario)
	}{
		{"LINQ-REL-001-S01", checkPortableRelationalRead},
		{"LINQ-REL-001-S02", checkPortableTransactionalRead},
		{"LINQ-REL-001-S03", checkPortableUUIDJSON},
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
			tc.check(s)
			version = s.facts[map[string]string{
				"postgres": "engine_version", "sqlite": "engine_version",
				"mysql": "server_version", "sqlserver": "version",
			}[name]]
			if version == "" {
				t.Fatal("relational read fixture did not verify an engine version")
			}
		}) {
			report, err := json.Marshal(map[string]string{
				"provider": name, "profile": profile, "engine_version": version,
				"scenario": tc.id, "status": "PASS",
			})
			if err != nil {
				t.Fatal("could not encode relational read evidence")
			}
			fmt.Printf("GOEF_RELATIONAL_QUERY_RESULT=%s\n", report)
		}
	}
}

func (s *scenario) seedRelationalRead() {
	s.t.Helper()
	s.createTable("CREATE TABLE goef_rel_plan (id BIGINT PRIMARY KEY, code VARCHAR(64) NOT NULL, price BIGINT NULL)",
		"DROP TABLE goef_rel_plan")
	s.createTable("CREATE TABLE goef_rel_subscription (id BIGINT PRIMARY KEY, plan_id BIGINT NOT NULL, "+
		"scope_key VARCHAR(64) NOT NULL, active BIGINT NOT NULL)", "DROP TABLE goef_rel_subscription")

	insertPlan := "INSERT INTO goef_rel_plan (id, code, price) VALUES (" +
		s.bind(1) + ", " + s.bind(2) + ", " + s.bind(3) + ")"
	for _, args := range [][]any{
		{1, "annual", nil},
		{2, "monthly", int64(9007199254740993)},
		{3, "other-team", 10},
		{4, "inactive", 20},
	} {
		s.execRelational(insertPlan, args...)
	}
	insertSubscription := "INSERT INTO goef_rel_subscription (id, plan_id, scope_key, active) VALUES (" +
		s.bind(1) + ", " + s.bind(2) + ", " + s.bind(3) + ", " + s.bind(4) + ")"
	for _, args := range [][]any{
		{1, 2, scopeKey, 1},
		{2, 1, scopeKey, 1},
		{3, 3, "other", 1},
		{4, 4, scopeKey, 0},
		{5, 5, scopeKey, 1},
	} {
		s.execRelational(insertSubscription, args...)
	}
}

func (s *scenario) execRelational(query string, args ...any) {
	s.t.Helper()
	if _, err := s.writer.ExecContext(s.ctx, query, args...); err != nil {
		s.t.Fatalf("could not seed relational fixture (native code %q)", s.code(err))
	}
}

func relationalCompiler(name string) queryable.SelectCompiler {
	switch name {
	case "postgres":
		return postgres.Compiler{Schema: "public"}
	case "sqlite":
		return sqlite.Compiler{Schema: "main"}
	case "mysql":
		return mysql.Compiler{Schema: "goef_smoke"}
	case "sqlserver":
		return sqlserver.Compiler{Schema: "goef_fixture"}
	default:
		panic("unknown relational provider")
	}
}

// compileRelationalFixture uses the same Go query shape on every adapter.
func compileRelationalFixture(s *scenario) (list, single queryable.Selection[relationalProjection]) {
	s.t.Helper()
	sub := queryable.Table[relationalSubscription](queryableEntity(s.t, model.Struct[relationalSubscription](
		"Subscription", nil, model.ToTable("goef_rel_subscription"), model.ColumnName("ID", "id"),
		model.ColumnName("PlanID", "plan_id"), model.ColumnName("Scope", "scope_key"), model.ColumnName("Active", "active"),
	)))
	plan := queryable.Table[relationalPlan](queryableEntity(s.t, model.Struct[relationalPlan](
		"Plan", nil, model.ToTable("goef_rel_plan"), model.ColumnName("ID", "id"),
		model.ColumnName("Code", "code"), model.ColumnName("Price", "price"),
	)))
	subID := queryable.Field[relationalSubscription, int64](sub, "ID")
	fk := queryable.Field[relationalSubscription, int64](sub, "PlanID")
	scope := queryable.Field[relationalSubscription, string](sub, "Scope")
	active := queryable.Field[relationalSubscription, int64](sub, "Active")
	pk := queryable.Field[relationalPlan, int64](plan, "ID")
	code := queryable.Field[relationalPlan, string](plan, "Code")
	price := queryable.Field[relationalPlan, *int64](plan, "Price")
	compiler := relationalCompiler(s.provider)
	q := queryable.InnerJoin(queryable.From(sub), fk, pk).
		Where(queryable.Equal(scope, scopeKey), queryable.Equal(active, int64(1))).
		OrderBy(queryable.Asc(code))
	list, err := queryable.Select[relationalProjection](compiler, q,
		queryable.Project(subID, "SubscriptionID"), queryable.Project(code, "Code"), queryable.Project(price, "Price"))
	if err != nil {
		s.t.Fatal(err)
	}
	single, err = queryable.Select[relationalProjection](compiler, q.Where(queryable.Equal(subID, int64(1))),
		queryable.Project(subID, "SubscriptionID"), queryable.Project(code, "Code"), queryable.Project(price, "Price"))
	if err != nil {
		s.t.Fatal(err)
	}
	return list, single
}

func checkPortableRelationalRead(s *scenario) {
	s.seedRelationalRead()
	want := s.driverRelationalRows()
	if len(want) != 2 || want[0].Code != "annual" || want[0].Price != nil ||
		want[1].Code != "monthly" || want[1].Price == nil || *want[1].Price != 9007199254740993 {
		s.t.Fatal("the direct driver control did not observe the expected fixture")
	}

	list, _ := compileRelationalFixture(s)
	trace := &relationalTrace{Backend: productionBackend(s)}
	got, err := list.List(s.ctx, trace)
	if err != nil || !reflect.DeepEqual(got, want) {
		s.t.Fatalf("typed join does not agree with the direct driver: %v", err)
	}
	if trace.calls != 1 || len(trace.command.Columns) != 3 ||
		!slices.Equal(trace.bindings, provider.Bindings{provider.Text(scopeKey), provider.Integer(1)}) {
		s.t.Fatal("the typed query did not send one narrow projection with two parameters")
	}
	sqlText := strings.ToUpper(trace.command.SQL)
	placeholders := strings.Contains(trace.command.SQL, s.bind(1)) && strings.Contains(trace.command.SQL, s.bind(2))
	if s.provider == "sqlite" || s.provider == "mysql" {
		placeholders = strings.Count(trace.command.SQL, "?") == 2
	}
	if !strings.Contains(sqlText, " INNER JOIN ") || !strings.Contains(sqlText, " AND ") ||
		!strings.Contains(sqlText, " ORDER BY ") || strings.Contains(trace.command.SQL, scopeKey) || !placeholders {
		s.t.Fatal("the query did not dispatch the join, conjunction, order and placeholders in SQL")
	}
	if s.db.Stats().InUse != 1 {
		s.t.Fatal("the result list left a lease borrowed")
	}
}

func checkPortableTransactionalRead(s *scenario) {
	s.seedRelationalRead()
	list, single := compileRelationalFixture(s)
	before := s.driverRelationalRows()
	// The fixture holds one slot and the transaction holds the other. Any
	// fallback to the pool cannot see the uncommitted write or obtain a slot.
	dialect := savepointDialects[s.provider]
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	tx, err := transaction.BeginWithOptions(ctx, s.db, dialect, sql.TxOptions{})
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() {
		if err := tx.Close(); err != nil {
			s.t.Error("could not close relational transaction")
		}
	}()
	const price int64 = 9007199254740995
	update := "UPDATE goef_rel_plan SET price = " + s.bind(1) + " WHERE id = " + s.bind(2)
	if _, err := tx.Exec(ctx, update, price, 2); err != nil {
		s.t.Fatalf("could not update the plan: %v", err)
	}
	got, found, err := single.FetchTx(ctx, tx)
	if err != nil || !found || got.SubscriptionID != 1 || got.Price == nil || *got.Price != price {
		s.t.Fatalf("the transactional typed read did not see its own write: %v", err)
	}
	rows, err := list.ListTx(ctx, tx)
	if err != nil || len(rows) != 2 || rows[1].Price == nil || *rows[1].Price != price {
		s.t.Fatalf("the transactional list did not see its own write: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		s.t.Fatalf("could not roll back relational transaction: %v", err)
	}
	if _, _, err := single.FetchTx(ctx, tx); !errors.Is(err, goeferr.ErrInvalidState) {
		s.t.Fatalf("the completed transaction accepted a read: %v", err)
	}
	if after := s.driverRelationalRows(); !reflect.DeepEqual(after, before) {
		s.t.Fatal("the independent driver observed data from the rolled-back transaction")
	}
	if s.db.Stats().InUse != 1 {
		s.t.Fatal("the rollback left a transaction lease borrowed")
	}
}

func (s *scenario) driverRelationalRows() []relationalProjection {
	s.t.Helper()
	query := "SELECT s.id, p.code, p.price FROM goef_rel_subscription s " +
		"INNER JOIN goef_rel_plan p ON s.plan_id = p.id WHERE s.scope_key = " + s.bind(1) +
		" AND s.active = " + s.bind(2) + " ORDER BY p.code"
	rows, err := s.writer.QueryContext(s.ctx, query, scopeKey, int64(1))
	if err != nil {
		s.t.Fatalf("direct driver control failed (native code %q)", s.code(err))
	}
	defer rows.Close()
	var results []relationalProjection
	for rows.Next() {
		var row relationalProjection
		if err := rows.Scan(&row.SubscriptionID, &row.Code, &row.Price); err != nil {
			s.t.Fatal("direct driver control could not decode a row")
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatalf("direct driver control failed to finish (native code %q)", s.code(err))
	}
	return results
}

type relationalTrace struct {
	provider.Backend
	calls    int
	command  provider.Command
	bindings provider.Bindings
}

func (b *relationalTrace) Acquire(ctx context.Context) (provider.Lease, error) {
	lease, err := b.Backend.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return relationalTraceLease{Lease: lease, trace: b}, nil
}

type relationalTraceLease struct {
	provider.Lease
	trace *relationalTrace
}

func (l relationalTraceLease) Query(ctx context.Context, command provider.Command, bindings provider.Bindings) (provider.Rows, error) {
	l.trace.calls++
	l.trace.command = command
	l.trace.bindings = slices.Clone(bindings)
	return l.Lease.Query(ctx, command, bindings)
}
