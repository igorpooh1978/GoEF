package queryable_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"uuid"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/expressions"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
)

func TestUUIDAndJSONProjection(t *testing.T) {
	t.Parallel()
	type record struct {
		ID      model.UUID
		Payload *json.RawMessage
	}
	mapped, err := model.Map(model.Struct[record]("Record", []string{"ID"}))
	if err != nil {
		t.Fatal(err)
	}
	dialect := newCompiler()
	plan, err := queryable.Compile(dialect, mapped.Entities()[0],
		expressions.EqualField[record, model.UUID]("ID"), "ID", "Payload")
	if err != nil {
		t.Fatal(err)
	}
	if dialect.shape.Predicate.Kind != provider.KindUUID || dialect.shape.Projection[1].Kind != provider.KindJSON ||
		!dialect.shape.Projection[1].Nullable {
		t.Fatalf("unexpected projection shape: %+v", dialect.shape)
	}

	id := model.UUID(uuid.NewV7())
	const document = `{"amount":9007199254740993.01}`
	borrowed := provider.JSON(document)
	for _, tc := range []struct {
		name    string
		input   provider.Value
		text    string
		err     error
		onClose func()
	}{
		{name: "SQL NULL", input: provider.Null{}},
		{name: "JSON null", input: provider.JSON("null"), text: "null"},
		{name: "exact integer and fraction", input: borrowed, text: document, onClose: func() { clear(borrowed) }},
		{name: "empty object", input: provider.JSON("{}"), text: "{}"},
		{name: "malformed value", input: provider.JSON("{"), err: goeferr.ErrMaterialization},
		{name: "binary kind rejected", input: provider.Binary("{}"), err: goeferr.ErrMaterialization},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &adapter{
				rows: &rows{
					values:  [][]provider.Value{{provider.UUID(id), tc.input}},
					onClose: tc.onClose,
				},
			}
			got, found, err := plan.Fetch(t.Context(), backend, id)
			if !errors.Is(err, tc.err) {
				t.Fatalf("fetch: got %v, want %v", err, tc.err)
			}
			if err != nil {
				if found || got != (record{}) {
					t.Fatalf("failed fetch returned a row: %+v", got)
				}
				return
			}
			if !found || got.ID != id || !reflect.DeepEqual(backend.lease.bindings, provider.Bindings{provider.UUID(id)}) {
				t.Fatalf("unexpected result or binding: %+v, %t", got, found)
			}
			if tc.text == "" && got.Payload != nil || tc.text != "" && (got.Payload == nil || string(*got.Payload) != tc.text) {
				t.Fatalf("unexpected payload: %+v, want %q", got.Payload, tc.text)
			}
		})
	}
}
