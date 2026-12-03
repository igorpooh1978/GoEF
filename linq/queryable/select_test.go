package queryable_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/provider"
)

type selectCompiler struct {
	compiler
	read queryable.SelectRead
}

func (c *selectCompiler) CompileSelect(read queryable.SelectRead) (string, error) {
	c.read = read
	return c.sql, c.err
}

func (*selectCompiler) SelectFeatures() queryable.SelectFeatures {
	return queryable.FeatureLeftJoin | queryable.FeatureCoalesce |
		queryable.FeatureComparison | queryable.FeatureUUIDPagination
}

func newSelectCompiler() *selectCompiler { return &selectCompiler{compiler: *newCompiler()} }

type selected struct{ Note label }

func selectionShape(t *testing.T, c *selectCompiler) queryable.Selection[selected] {
	t.Helper()
	entity := settingsEntity(t)
	left := queryable.Table[settings](entity)
	right := queryable.Table[settings](entity)
	leftKey := queryable.Field[settings, string](left, "Key")
	rightKey := queryable.Field[settings, string](right, "Key")
	leftBytes := queryable.Field[settings, payload](left, "Payload")
	nullable := queryable.Field[settings, *revision](left, "Revision")
	note := queryable.Field[settings, label](right, "Note")
	binary := payload{1, 2}
	base := queryable.From(left).Where(queryable.Equal(leftBytes, binary))
	filtered := queryable.InnerJoin(base, leftKey, rightKey).
		Where(queryable.EqualNullable(nullable, revision(4))).
		OrderBy(queryable.Desc(note))
	binary[0] = 9
	plan, err := queryable.Select[selected](c, filtered, queryable.Project(note, "Note"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.read.AtMostTwo || len(c.read.Tables) != 2 || len(c.read.Joins) != 1 || len(c.read.Filters) != 2 ||
		c.read.Joins[0].Left.Name != "key_name" || c.read.Joins[0].Right.Table != 1 ||
		len(c.read.Order) != 1 || !c.read.Order[0].Desc || c.read.Projection[0].Table != 1 {
		t.Fatalf("unexpected compiled read: %#v", c.read)
	}
	return plan
}

func TestSelectionListAndSingle(t *testing.T) {
	plan := selectionShape(t, newSelectCompiler())
	backend := &adapter{rows: &rows{values: [][]provider.Value{{provider.Text("first")}, {provider.Text("second")}}}}
	got, err := plan.List(t.Context(), backend)
	if err != nil || !reflect.DeepEqual(got, []selected{{"first"}, {"second"}}) ||
		!reflect.DeepEqual(backend.lease.bindings, provider.Bindings{provider.Binary{1, 2}, provider.Integer(4)}) {
		t.Fatalf("list or parameter bindings changed: %#v, %v", got, err)
	}

	backend.rows = &rows{}
	got, err = plan.List(t.Context(), backend)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list: %#v, %v", got, err)
	}

	backend.rows = &rows{values: [][]provider.Value{{provider.Text("partial")}}, terminal: nativeErr}
	if result, err := plan.List(t.Context(), backend); result != nil || !errors.Is(err, nativeErr) ||
		!backend.rows.closed || backend.lease.disposition != provider.Discard {
		t.Fatalf("late error exposed a result or leaked the stream: %#v, %v", result, err)
	}
	backend.rows = &rows{values: [][]provider.Value{{provider.Integer(1)}}}
	if result, err := plan.List(t.Context(), backend); result != nil || !errors.Is(err, goeferr.ErrMaterialization) {
		t.Fatalf("invalid row exposed a result: %#v, %v", result, err)
	}

	backend.rows = &rows{values: [][]provider.Value{{provider.Text("first")}, {provider.Text("second")}}}
	if result, found, err := plan.Fetch(t.Context(), backend); result != (selected{}) || found || !errors.Is(err, goeferr.ErrMultipleResults) {
		t.Fatalf("duplicate rows returned %#v, %v, %v", result, found, err)
	}
}

type transactionReaderFunc func(context.Context, provider.Descriptor, provider.Command, provider.Bindings, func(provider.Rows) error) error

func (read transactionReaderFunc) ReadTransaction(ctx context.Context, d provider.Descriptor, command provider.Command, bindings provider.Bindings, consume func(provider.Rows) error) error {
	return read(ctx, d, command, bindings, consume)
}

func TestSelectionTransactionDiscardsPartialResults(t *testing.T) {
	plan := selectionShape(t, newSelectCompiler())
	tx := transactionReaderFunc(func(ctx context.Context, d provider.Descriptor, _ provider.Command, _ provider.Bindings, consume func(provider.Rows) error) error {
		if ctx != t.Context() || d != dialect {
			t.Fatal("transaction context or dialect changed")
		}
		received := &rows{values: [][]provider.Value{{provider.Text("partial")}}, closeErr: nativeErr}
		return errors.Join(consume(received), received.Close(ctx))
	})
	if result, err := plan.ListTx(t.Context(), tx); result != nil || !errors.Is(err, nativeErr) {
		t.Fatalf("list with cleanup failure: %#v, %v", result, err)
	}
	if result, found, err := plan.FetchTx(t.Context(), tx); result != (selected{}) || found || !errors.Is(err, nativeErr) {
		t.Fatalf("fetch with cleanup failure: %#v, %t, %v", result, found, err)
	}
}

func TestSelectRejectsInvalidShape(t *testing.T) {
	src := queryable.Table[settings](settingsEntity(t))
	other := queryable.Table[settings](settingsEntity(t))
	note := queryable.Field[settings, label](src, "Note")
	foreign := queryable.Field[settings, label](other, "Note")
	key := queryable.Field[settings, label](src, "Key")
	base := queryable.From(src)
	project := queryable.Project(note, "Note")
	for _, tc := range []struct {
		name  string
		shape queryable.Query
		proj  []queryable.Projection
	}{
		{"unrelated projection", base, []queryable.Projection{queryable.Project(foreign, "Note")}},
		{"wrong column type", base, []queryable.Projection{queryable.Project(key, "Note")}},
		{"unknown target", base, []queryable.Projection{queryable.Project(note, "Unknown")}},
		{"duplicate target", base, []queryable.Projection{project, project}},
		{"empty projection", base, nil},
		{"invalid predicate", base.Where(queryable.Equal(foreign, "unbound")), []queryable.Projection{project}},
		{"invalid sort", base.OrderBy(queryable.Asc(foreign)), []queryable.Projection{project}},
		{"invalid join left", queryable.InnerJoin(base, foreign, note), []queryable.Projection{project}},
		{"invalid join right", queryable.InnerJoin(base, note, key), []queryable.Projection{project}},
		{"zero query", queryable.Query{}, []queryable.Projection{project}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newSelectCompiler()
			if _, err := queryable.Select[selected](c, tc.shape, tc.proj...); !errors.Is(err, goeferr.ErrQueryTranslation) ||
				len(c.read.Tables) != 0 {
				t.Fatalf("invalid shape reached compiler or returned wrong error: %v", err)
			}
		})
	}
	broken := newSelectCompiler()
	broken.err = nativeErr
	if _, err := queryable.Select[selected](broken, base, project); !errors.Is(err, goeferr.ErrQueryTranslation) || errors.Is(err, nativeErr) {
		t.Fatalf("compiler failure escaped or returned wrong error: %v", err)
	}
}

func TestSelectionRejectsInvalidExecution(t *testing.T) {
	plan := selectionShape(t, newSelectCompiler())
	backend := &adapter{}
	if got, err := plan.ListSessionNeutral(t.Context(), backend); got != nil || !errors.Is(err, goeferr.ErrUnsupportedFeature) {
		t.Fatalf("unsupported reviewed list returned %v, %v", got, err)
	}
	if _, found, err := plan.FetchSessionNeutral(t.Context(), backend); found || !errors.Is(err, goeferr.ErrUnsupportedFeature) {
		t.Fatalf("unsupported reviewed fetch returned %v, %v", found, err)
	}
	if got, err := plan.ListTx(t.Context(), transactionReaderFunc(nil)); got != nil || !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("nil transaction returned %v, %v", got, err)
	}
	var zero queryable.Selection[selected]
	if got, err := zero.List(t.Context(), backend); got != nil || !errors.Is(err, goeferr.ErrInvalidState) {
		t.Fatalf("zero plan returned %v, %v", got, err)
	}
}
