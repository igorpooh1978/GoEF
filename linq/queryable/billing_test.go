package queryable_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
)

type billingPayment struct {
	ID      model.UUID
	Code    string
	State   string
	Expires time.Time
}
type billingTariff struct {
	Code    string
	Title   string
	Message *string
}
type billingReadResult struct {
	Title    string
	RawTitle *string
}

func billingSource[T any](t *testing.T, name string) queryable.Source[T] {
	t.Helper()
	mapped, err := model.Map(model.Struct[T](name, nil))
	if err != nil {
		t.Fatal(err)
	}
	return queryable.Table[T](mapped.Entities()[0])
}

func TestPaymentOuterProjectionAndPageBindings(t *testing.T) {
	payments := billingSource[billingPayment](t, "payments")
	tariffs := billingSource[billingTariff](t, "tariffs")
	id := queryable.Field[billingPayment, model.UUID](payments, "ID")
	code := queryable.Field[billingPayment, string](payments, "Code")
	state := queryable.Field[billingPayment, string](payments, "State")
	expires := queryable.Field[billingPayment, time.Time](payments, "Expires")
	rCode := queryable.Field[billingTariff, string](tariffs, "Code")
	title := queryable.Field[billingTariff, string](tariffs, "Title")
	base := queryable.LeftJoin(queryable.From(payments), code, rCode)
	cutoff := time.Now().UTC()
	filtered := base.Where(queryable.NotEqual(state, "complimentary"), queryable.LessThan(expires, cutoff))
	cursor := model.UUID{0: 1, 6: 0x70, 8: 0x80}
	captured := cursor
	page := queryable.PageAfterUUID(filtered, id, &cursor, 5)
	cursor[0] = 2
	compiler := newSelectCompiler()
	read, err := queryable.Select[billingReadResult](compiler, page,
		queryable.CoalesceProject(title, code, "Title"), queryable.Project(title, "RawTitle"))
	if err != nil {
		t.Fatal(err)
	}
	shape := compiler.read
	if len(shape.Joins) != 1 || !shape.Joins[0].Outer ||
		!reflect.DeepEqual(shape.Comparisons, []queryable.Comparison{
			queryable.CompareNotEqual, queryable.CompareLess, queryable.CompareUUIDAfter,
		}) || !shape.Limit || !shape.Order[0].CanonicalUUID ||
		shape.Projection[0].Nullable || !shape.Projection[1].Nullable || shape.Fallbacks[0].Name != "Code" {
		t.Fatalf("unexpected compiled page shape: %#v", shape)
	}
	wantArgs := provider.Bindings{provider.Text("complimentary"), provider.Timestamp(cutoff),
		provider.UUID(captured), provider.Integer(5)}
	data := [][]provider.Value{{provider.Text("missing-tariff"), provider.Null{}}}
	backend := &adapter{rows: &rows{values: data}}
	got, err := read.List(t.Context(), backend)
	if err != nil || len(got) != 1 || got[0].Title != "missing-tariff" || got[0].RawTitle != nil ||
		!reflect.DeepEqual(backend.lease.bindings, wantArgs) {
		t.Fatalf("unexpected detached list or altered arguments: %#v, %v", got, err)
	}
	backend.rows = &rows{values: [][]provider.Value{{provider.Text("present"), provider.Text("present")}}}
	one, found, err := read.Fetch(t.Context(), backend)
	wantArgs[3] = provider.Integer(2)
	if err != nil || !found || one.RawTitle == nil || *one.RawTitle != "present" ||
		!reflect.DeepEqual(backend.lease.bindings, wantArgs) {
		t.Fatalf("bounded fetch failed: %#v, %v, %v", one, found, err)
	}
	backend.rows = &rows{}
	if _, err := read.List(t.Context(), backend); err != nil || backend.lease.bindings[3] != provider.Integer(5) {
		t.Fatalf("single-result terminal altered page bindings: %v", err)
	}
	first, err := queryable.Select[billingReadResult](compiler,
		queryable.PageAfterUUID(page, id, nil, 1),
		queryable.CoalesceProject(title, code, "Title"))
	if err != nil || len(compiler.read.Filters) != 2 {
		t.Fatalf("first page retained a cursor: %v", err)
	}
	backend.rows = &rows{}
	if _, _, err := first.Fetch(t.Context(), backend); err != nil || backend.lease.bindings[2] != provider.Integer(1) {
		t.Fatalf("first-page fetch expanded limit: %v", err)
	}
}

func TestPaymentReadRejectsMismatchedTypes(t *testing.T) {
	payments := billingSource[billingPayment](t, "payments")
	tariffs := billingSource[billingTariff](t, "tariffs")
	code := queryable.Field[billingPayment, string](payments, "Code")
	id := queryable.Field[billingPayment, model.UUID](payments, "ID")
	title := queryable.Field[billingTariff, string](tariffs, "Title")
	rCode := queryable.Field[billingTariff, string](tariffs, "Code")
	base := queryable.From(payments)
	joined := queryable.LeftJoin(base, code, rCode)
	var missing queryable.Column[billingTariff, string]
	for _, tc := range []struct {
		name string
		q    queryable.Query
		proj queryable.Projection
	}{
		{"right column to scalar", joined, queryable.Project(title, "Title")},
		{"zero fallback", joined, queryable.CoalesceProject(title, missing, "Title")},
		{"unrelated fallback", base, queryable.CoalesceProject(code, title, "Title")},
		{"negative page", queryable.PageAfterUUID(joined, id, nil, -1), queryable.Project(code, "Title")},
		{"bad UUID field", queryable.PageAfterUUID(base, queryable.Field[billingPayment, model.UUID](payments, "Code"), nil, 2), queryable.Project(code, "Title")},
		{"unorderable comparison", base.Where(queryable.LessThan(id, model.UUID{})), queryable.Project(code, "Title")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newSelectCompiler()
			if _, err := queryable.Select[billingReadResult](c, tc.q, tc.proj); !errors.Is(err, goeferr.ErrQueryTranslation) ||
				len(c.read.Tables) != 0 {
				t.Fatalf("invalid shape reached compiler or returned wrong error: %v", err)
			}
		})
	}
}

type legacySelectCompiler struct {
	compiler
	calls int
}

func (c *legacySelectCompiler) CompileSelect(queryable.SelectRead) (string, error) {
	c.calls++
	return c.sql, nil
}

func TestBillingReadRequiresCompilerFeatures(t *testing.T) {
	payments := billingSource[billingPayment](t, "payments")
	id := queryable.Field[billingPayment, model.UUID](payments, "ID")
	code := queryable.Field[billingPayment, string](payments, "Code")
	base := queryable.From(payments)
	project := queryable.Project(code, "Title")
	legacy := &legacySelectCompiler{compiler: *newCompiler()}
	if _, err := queryable.Select[billingReadResult](legacy, base, project); err != nil || legacy.calls != 2 {
		t.Fatalf("legacy compiler did not receive an ordinary read: %v", err)
	}
	withPage := queryable.PageAfterUUID(base, id, nil, 1)
	if _, err := queryable.Select[billingReadResult](legacy, withPage, project); !errors.Is(err, goeferr.ErrUnsupportedFeature) ||
		legacy.calls != 2 {
		t.Fatalf("legacy compiler silently received a paged read: %v", err)
	}
}
