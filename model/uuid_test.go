package model_test

import (
	"encoding/json"
	"strings"
	"testing"
	"uuid"

	"github.com/igorpooh1978/GoEF/model"
)

func TestUUIDTextAndSQL(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"00000000-0000-0000-0000-000000000000",
		"349230e3-7c88-47a6-a33e-6bde22b4100f",
		"0194f2c8-f7ab-7abc-8001-102030405060",
		uuid.NewV7().String(),
	} {
		t.Run(text, func(t *testing.T) {
			id, err := model.ParseUUID(strings.ToUpper(text))
			if err != nil || id.String() != text {
				t.Fatalf("ParseUUID: got %v, %v", id, err)
			}
			value, err := id.Value()
			if err != nil || value != text {
				t.Fatalf("Value: got %v, %v", value, err)
			}
			for _, input := range []any{value, []byte(text), [16]byte(id)} {
				var decoded model.UUID
				if err := decoded.Scan(input); err != nil || decoded != id {
					t.Fatalf("Scan(%T): got %v, %v", input, decoded, err)
				}
			}
			data, err := json.Marshal(id)
			if err != nil || string(data) != "\""+text+"\"" {
				t.Fatalf("Marshal: got %s, %v", data, err)
			}
			var decoded model.UUID
			if err := json.Unmarshal(data, &decoded); err != nil || decoded != id {
				t.Fatalf("Unmarshal: got %v, %v", decoded, err)
			}
		})
	}
}

func TestUUIDRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	const secret = "private invalid ID"
	var target *model.UUID
	if err := target.Scan(secret); err == nil {
		t.Fatal("Scan accepted a nil destination")
	}
	if err := target.UnmarshalText([]byte(secret)); err == nil {
		t.Fatal("UnmarshalText accepted a nil destination")
	}
	id := model.UUID(uuid.NewV7())
	for _, invalid := range []any{nil, secret, []byte(secret), 14} {
		copy := id
		if err := copy.Scan(invalid); err == nil || strings.Contains(err.Error(), secret) || copy != id {
			t.Fatalf("Scan(%T) changed the target or returned an unsafe diagnostic", invalid)
		}
	}
	if _, err := model.ParseUUID(secret); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("ParseUUID failed to validate input with a safe diagnostic")
	}
}

func TestUUIDAndJSONTypeBindings(t *testing.T) {
	t.Parallel()
	type record struct {
		ID      model.UUID
		Parent  *model.UUID
		Data    json.RawMessage
		Payload *json.RawMessage
	}
	mapped, err := model.Map(model.Struct[record]("Record", []string{"ID"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dialect model.TypeProvider
		id      string
		json    string
	}{
		{model.TypePostgreSQL, "uuid", "jsonb"},
		{model.TypeSQLite, "TEXT", "TEXT"},
		{model.TypeMySQL, "char(36) CHARACTER SET ascii COLLATE ascii_bin", "json"},
		{model.TypeSQLServer, "uniqueidentifier", "nvarchar(max)"},
	} {
		t.Run(string(tc.dialect), func(t *testing.T) {
			bound, err := model.BindTypes(mapped, tc.dialect)
			if err != nil {
				t.Fatal(err)
			}
			fields := bound.Entities()[0].Properties
			for i, field := range fields {
				kind, storeType := model.ScalarUUID, tc.id
				if i >= 2 {
					kind, storeType = model.ScalarJSON, tc.json
				}
				if field.Kind != kind || field.StoreType != storeType || field.Nullable != (i%2 == 1) {
					t.Errorf("property %d: unexpected binding %+v", i, field)
				}
			}
		})
	}
}
