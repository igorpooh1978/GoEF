package relsql

import (
	"errors"
	"strings"
	"testing"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/provider"
)

func column(table int, name string) queryable.ColumnRead {
	return queryable.ColumnRead{Table: table, ReadColumn: queryable.ReadColumn{Name: name}}
}

func testRead() queryable.SelectRead {
	id := column(0, "I]D")
	id.Kind = provider.KindUUID
	code := column(1, "Co`de")
	return queryable.SelectRead{
		Tables:     []string{`team"s`, "plan"},
		Joins:      []queryable.JoinRead{{Left: column(0, "PlanID"), Right: column(1, "ID")}},
		Filters:    []queryable.ColumnRead{id, code},
		Order:      []queryable.OrderRead{{Column: code, Desc: true}, {Column: id}},
		Projection: []queryable.ColumnRead{id, code},
	}
}

func TestSelectDialects(t *testing.T) {
	for _, tc := range []struct {
		dialect, schema, want string
	}{
		{"postgres", "public", `SELECT t0."I]D", t1."Co` + "\x60" + `de" FROM "public"."team""s" AS t0 INNER JOIN "public"."plan" AS t1 ON t0."PlanID" = t1."ID" WHERE t0."I]D" = $1 AND t1."Co` + "\x60" + `de" = $2 ORDER BY t1."Co` + "\x60" + `de" DESC, t0."I]D" ASC`},
		{"sqlite", "", `SELECT t0."I]D", t1."Co` + "\x60" + `de" FROM "team""s" AS t0 INNER JOIN "plan" AS t1 ON t0."PlanID" = t1."ID" WHERE t0."I]D" = ? AND t1."Co` + "\x60" + `de" = ? ORDER BY t1."Co` + "\x60" + `de" DESC, t0."I]D" ASC`},
		{"mysql", "", "SELECT t0.\x60I]D\x60, t1.\x60Co\x60\x60de\x60 FROM \x60team\"s\x60 AS t0 INNER JOIN \x60plan\x60 AS t1 ON t0.\x60PlanID\x60 = t1.\x60ID\x60 WHERE t0.\x60I]D\x60 = ? AND t1.\x60Co\x60\x60de\x60 = ? ORDER BY t1.\x60Co\x60\x60de\x60 DESC, t0.\x60I]D\x60 ASC"},
		{"sqlserver", "dbo", `SELECT CAST(t0.[I]]D] AS char(36)), t1.[Co` + "\x60" + `de] FROM [dbo].[team"s] AS t0 INNER JOIN [dbo].[plan] AS t1 ON t0.[PlanID] = t1.[ID] WHERE t0.[I]]D] = @p1 AND t1.[Co` + "\x60" + `de] = @p2 ORDER BY t1.[Co` + "\x60" + `de] DESC, t0.[I]]D] ASC`},
	} {
		t.Run(tc.dialect, func(t *testing.T) {
			got, err := (Compiler{Provider: tc.dialect, Schema: tc.schema}).Compile(testRead())
			if err != nil || got != tc.want {
				t.Fatalf("got %q (%v), want %q", got, err, tc.want)
			}
			read := testRead()
			read.AtMostTwo = true
			got, err = (Compiler{Provider: tc.dialect, Schema: tc.schema}).Compile(read)
			want := tc.want + " LIMIT 2"
			if tc.dialect == "sqlserver" {
				want = strings.Replace(tc.want, "SELECT ", "SELECT TOP (2) ", 1)
			}
			if err != nil || got != want {
				t.Fatalf("bounded read got %q (%v), want %q", got, err, want)
			}
		})
	}
}

func TestSelectRejectsInvalidLayout(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Compiler, *queryable.SelectRead)
	}{
		{"no tables", func(_ *Compiler, read *queryable.SelectRead) { read.Tables = nil }},
		{"no projection", func(_ *Compiler, read *queryable.SelectRead) { read.Projection = nil }},
		{"wrong join count", func(_ *Compiler, read *queryable.SelectRead) { read.Joins = nil }},
		{"missing postgres schema", func(c *Compiler, _ *queryable.SelectRead) { c.Schema = "" }},
		{"bad schema", func(c *Compiler, _ *queryable.SelectRead) { c.Schema += "\x00" }},
		{"bad table", func(_ *Compiler, read *queryable.SelectRead) { read.Tables[0] = strings.Repeat("a", 64) }},
		{"bad dialect", func(c *Compiler, _ *queryable.SelectRead) { c.Provider = "" }},
		{"bad projection", func(_ *Compiler, read *queryable.SelectRead) { read.Projection[0].Name = "" }},
		{"bad left key", func(_ *Compiler, read *queryable.SelectRead) { read.Joins[0].Left.Table = -1 }},
		{"bad right key", func(_ *Compiler, read *queryable.SelectRead) { read.Joins[0].Right.Table = 0 }},
		{"bad filter", func(_ *Compiler, read *queryable.SelectRead) { read.Filters[0].Table = 2 }},
		{"bad order", func(_ *Compiler, read *queryable.SelectRead) { read.Order[0].Column.Name = "\xff" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, read := Compiler{Provider: "postgres", Schema: "public"}, testRead()
			tc.edit(&c, &read)
			if sql, err := c.Compile(read); sql != "" || !errors.Is(err, goeferr.ErrQueryTranslation) {
				t.Fatalf("invalid shape returned %q, %v", sql, err)
			}
		})
	}
}
