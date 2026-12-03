package relsql

import (
	"errors"
	"strings"
	"testing"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/provider"
)

func billingRead() queryable.SelectRead {
	id := column(0, "ID")
	id.Kind = provider.KindUUID
	mode, cutoff := column(0, "Mode"), column(0, "Expires")
	title, code := column(1, "Title"), column(0, "Code")
	title.Kind, code.Kind = provider.KindText, provider.KindText
	return queryable.SelectRead{
		Tables:      []string{"payments", "plans"},
		Joins:       []queryable.JoinRead{{Left: code, Right: column(1, "Code"), Outer: true}},
		Projection:  []queryable.ColumnRead{title, id},
		Fallbacks:   map[int]queryable.ColumnRead{0: code},
		Filters:     []queryable.ColumnRead{mode, cutoff, id},
		Comparisons: []queryable.Comparison{queryable.CompareNotEqual, queryable.CompareLess, queryable.CompareUUIDAfter},
		Order:       []queryable.OrderRead{{Column: id, CanonicalUUID: true}},
		Limit:       true,
	}
}

func TestBillingReadSQL(t *testing.T) {
	for _, tc := range []struct {
		dialect, key, comparisons, limit string
	}{
		{"postgres", `t0."ID"`, `t0."Mode" <> $1 AND t0."Expires" < $2 AND `, " LIMIT $4"},
		{"sqlite", `(LOWER(t0."ID") COLLATE BINARY)`, `t0."Mode" <> ? AND t0."Expires" < ? AND `, " LIMIT ?"},
		{"mysql", "CAST(LOWER(t0.`ID`) AS BINARY)", "t0.`Mode` <> ? AND t0.`Expires` < ? AND ", " LIMIT ?"},
		{"sqlserver", "(LOWER(CONVERT(char(36), t0.[ID])) COLLATE Latin1_General_100_BIN2)", "t0.[Mode] <> @p1 AND t0.[Expires] < @p2 AND ", "TOP (@p4) "},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			read := billingRead()
			read.AtMostTwo = true // The already-bound page limit caps both terminals.
			compiler := Compiler{Provider: tc.dialect, Schema: "fixture"}
			got, err := compiler.Compile(read)
			if err != nil {
				t.Fatal(err)
			}
			cursor := compiler.parameter(3)
			for _, fragment := range []string{
				"COALESCE(t1.", " LEFT JOIN ", tc.limit,
				" WHERE " + tc.comparisons + tc.key + " > " + cursor,
				" ORDER BY " + tc.key + " ASC",
			} {
				if !strings.Contains(got, fragment) {
					t.Fatalf("SQL omitted %q: %s", fragment, got)
				}
			}
		})
	}
}

func TestBillingReadRejectsMalformedIR(t *testing.T) {
	compiler := Compiler{Provider: "postgres", Schema: "public"}
	for _, tc := range []struct {
		name string
		edit func(*queryable.SelectRead)
	}{
		{"comparison count", func(r *queryable.SelectRead) { r.Comparisons = r.Comparisons[:2] }},
		{"unknown comparison", func(r *queryable.SelectRead) { r.Comparisons[0] = 100 }},
		{"invalid cursor kind", func(r *queryable.SelectRead) { r.Filters[2].Kind = provider.KindText }},
		{"invalid order kind", func(r *queryable.SelectRead) { r.Order[0].Column.Kind = provider.KindText }},
		{"invalid fallback index", func(r *queryable.SelectRead) { r.Fallbacks[2] = r.Fallbacks[0] }},
		{"invalid fallback table", func(r *queryable.SelectRead) { r.Fallbacks[0] = column(2, "Code") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := billingRead()
			tc.edit(&read)
			if sql, err := compiler.Compile(read); sql != "" || !errors.Is(err, goeferr.ErrQueryTranslation) {
				t.Fatalf("invalid shape returned %q, %v", sql, err)
			}
		})
	}
}
