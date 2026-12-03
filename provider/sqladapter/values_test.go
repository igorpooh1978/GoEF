package sqladapter

import (
	"reflect"
	"testing"
	"uuid"

	"github.com/igorpooh1978/GoEF/provider"
)

func TestUUIDAndJSONDriverValues(t *testing.T) {
	t.Parallel()
	const uuidText = "0194f2c8-f7ab-7abc-8001-102030405060"
	id := uuid.MustParse(uuidText)
	const document = `{"amount":9007199254740993.01}`

	for _, tc := range []struct {
		name      string
		kind      provider.Kind
		raw       any
		converted provider.Value
		argument  string
	}{
		{"uuid text", provider.KindUUID, uuidText, provider.UUID(id), uuidText},
		{"uuid text bytes", provider.KindUUID, []byte(uuidText), provider.UUID(id), uuidText},
		{"uuid native bytes", provider.KindUUID, [16]byte(id), provider.UUID(id), uuidText},
		{"json text", provider.KindJSON, document, provider.JSON(document), document},
		{"json raw bytes", provider.KindJSON, []byte(document), provider.JSON(document), document},
		{"json null", provider.KindJSON, []byte("null"), provider.JSON("null"), "null"},
		{"json empty object", provider.KindJSON, []byte("{}"), provider.JSON("{}"), "{}"},
		{"json empty array", provider.KindJSON, []byte("[]"), provider.JSON("[]"), "[]"},
		{"json empty string", provider.KindJSON, []byte(`""`), provider.JSON(`""`), `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := cellValue(tc.raw, provider.Column{Kind: tc.kind}, false)
			if !ok || !reflect.DeepEqual(got, tc.converted) {
				t.Fatalf("read: got %v, %t, want %v", got, ok, tc.converted)
			}
			if got := sqlValue(got); got != tc.argument {
				t.Fatalf("bind: got %v, want %s", got, tc.argument)
			}
		})
	}

	for _, kind := range []provider.Kind{provider.KindUUID, provider.KindJSON} {
		if got, ok := cellValue(nil, provider.Column{Kind: kind, Nullable: true}, false); !ok || got != (provider.Null{}) {
			t.Fatalf("SQL NULL for kind %v yielded %v, %t", kind, got, ok)
		}
		if _, ok := cellValue(nil, provider.Column{Kind: kind}, false); ok {
			t.Fatalf("required kind %v accepted SQL NULL", kind)
		}
	}

	for _, tc := range []struct {
		raw  any
		kind provider.Kind
	}{
		{"invalid UUID", provider.KindUUID},
		{[]byte("invalid UUID"), provider.KindUUID},
		{23, provider.KindUUID},
		{[]byte{}, provider.KindJSON},
		{"{", provider.KindJSON},
		{23, provider.KindJSON},
	} {
		if got, ok := cellValue(tc.raw, provider.Column{Kind: tc.kind}, false); got != nil || ok {
			t.Fatalf("accepted %v as kind %v: got %v", tc.raw, tc.kind, got)
		}
	}
}
