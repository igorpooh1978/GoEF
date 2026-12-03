package driverlab

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/model"
	"github.com/igorpooh1978/GoEF/provider"
)

type relationalDocument struct {
	ID      model.UUID
	Details *json.RawMessage
}

func checkPortableUUIDJSON(s *scenario) {
	s.t.Helper()
	const table = "goef_rel_document"
	mapped, err := model.Map(model.Struct[relationalDocument](
		"Document", nil, model.ToTable(table), model.ColumnName("ID", "id"), model.ColumnName("Details", "details"),
	))
	if err != nil {
		s.t.Fatal(err)
	}
	bound, err := model.BindTypes(mapped, model.TypeProvider(s.provider))
	if err != nil {
		s.t.Fatal(err)
	}
	columns := bound.Entities()[0].Properties
	wantTypes := map[string][2]string{
		"postgres":  {"uuid", "jsonb"},
		"mysql":     {"char(36) CHARACTER SET ascii COLLATE ascii_bin", "json"},
		"sqlite":    {"TEXT", "TEXT"},
		"sqlserver": {"uniqueidentifier", "nvarchar(max)"},
	}[s.provider]
	if columns[0].StoreType != wantTypes[0] || columns[1].StoreType != wantTypes[1] ||
		columns[0].Nullable || !columns[1].Nullable {
		s.t.Fatal("UUID and JSON storage types or nullability do not match the provider profile")
	}
	s.createTable("CREATE TABLE "+table+" (id "+columns[0].StoreType+" NOT NULL PRIMARY KEY, details "+columns[1].StoreType+" NULL)",
		"DROP TABLE "+table)

	s.readBackend = productionBackend(s)
	reader := productionLease(s)
	insert := provider.Command{
		SQL:   "INSERT INTO " + table + " (id, details) VALUES (" + s.bind(1) + ", " + s.bind(2) + ")",
		Slots: []provider.Slot{{Kind: provider.KindUUID}, {Kind: provider.KindJSON, Nullable: true}},
	}
	documents := []string{"", "null", "{}", "[]", "\"\"", "{\"exact\":9007199254740993}"}
	ids := make([]model.UUID, len(documents))
	for i, document := range documents {
		id, err := model.ParseUUID(fmt.Sprintf("018f0cb8-0500-724b-bbbb-%012x", i+1))
		if err != nil {
			s.t.Fatal("invalid fixture UUIDv7")
		}
		ids[i] = id
		var cell provider.Value = provider.Null{}
		if document != "" {
			cell = provider.JSON(document)
		}
		result, err := reader.lease.Exec(s.ctx, insert, provider.Bindings{provider.UUID(id), cell})
		if err != nil || !result.RowsAffectedKnown || result.RowsAffected != 1 {
			s.t.Fatalf("could not write bound UUID and JSON values: %v", err)
		}
	}
	if err := reader.finish(provider.Discard); err != nil {
		s.t.Fatal("could not release the type fixture writer")
	}

	src := queryable.Table[relationalDocument](mapped.Entities()[0])
	key := queryable.Field[relationalDocument, model.UUID](src, "ID")
	details := queryable.Field[relationalDocument, *json.RawMessage](src, "Details")
	trace := &relationalTrace{Backend: s.readBackend}
	for i, id := range ids {
		selection, err := queryable.Select[relationalDocument](relationalCompiler(s.provider),
			queryable.From(src).Where(queryable.Equal(key, id)),
			queryable.Project(key, "ID"), queryable.Project(details, "Details"))
		if err != nil {
			s.t.Fatal(err)
		}
		got, found, err := selection.Fetch(s.ctx, trace)
		if err != nil || !found || got.ID != id {
			s.t.Fatalf("typed UUID filter and projection did not round-trip: %v", err)
		}
		if len(trace.bindings) != 1 || trace.bindings[0] != provider.UUID(id) {
			s.t.Fatal("UUID equality did not dispatch a typed UUID parameter")
		}
		if !sameJSONDocument(got.Details, documents[i]) {
			s.t.Fatal("the typed read did not preserve SQL NULL or the exact JSON value")
		}
	}
	if trace.calls != len(documents) || s.db.Stats().InUse != 1 {
		s.t.Fatal("UUID and JSON reads did not dispatch or release their leases as expected")
	}
}

func sameJSONDocument(got *json.RawMessage, want string) bool {
	if got == nil || want == "" {
		return got == nil && want == ""
	}
	var compact bytes.Buffer
	return json.Compact(&compact, *got) == nil && compact.String() == want
}
