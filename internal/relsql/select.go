// Package relsql renders GoEF's relational read plan for the bundled dialects.
package relsql

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/linq/queryable"
	"github.com/igorpooh1978/GoEF/provider"
)

// Compiler is embedded in the concrete dialect entry points through delegation.
type Compiler struct {
	Provider string
	Schema   string
}

// Compile renders a parameterized SELECT for one of the bundled dialects.
func (c Compiler) Compile(read queryable.SelectRead) (string, error) {
	if len(read.Tables) == 0 || len(read.Projection) == 0 || len(read.Joins) != len(read.Tables)-1 ||
		(c.Provider == "postgres" && c.Schema == "") {
		return "", goeferr.NewQueryTranslation()
	}
	tables := make([]string, len(read.Tables))
	for i, name := range read.Tables {
		table, ok := c.quote(name)
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if c.Schema != "" {
			schema, ok := c.quote(c.Schema)
			if !ok {
				return "", goeferr.NewQueryTranslation()
			}
			table = schema + "." + table
		}
		tables[i] = table + " AS " + alias(i)
	}

	var sql strings.Builder
	sql.WriteString("SELECT ")
	if read.AtMostTwo && c.Provider == "sqlserver" {
		sql.WriteString("TOP (2) ")
	}
	for i, column := range read.Projection {
		if i > 0 {
			sql.WriteString(", ")
		}
		name, ok := c.column(column, len(tables))
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if c.Provider == "sqlserver" && column.Kind == provider.KindUUID {
			name = "CAST(" + name + " AS char(36))"
		}
		sql.WriteString(name)
	}
	sql.WriteString(" FROM ")
	sql.WriteString(tables[0])
	for i, join := range read.Joins {
		rightIndex := i + 1
		left, leftOK := c.column(join.Left, rightIndex)
		right, rightOK := c.column(join.Right, rightIndex+1)
		if !leftOK || !rightOK || join.Right.Table != rightIndex {
			return "", goeferr.NewQueryTranslation()
		}
		sql.WriteString(" INNER JOIN " + tables[rightIndex] + " ON " + left + " = " + right)
	}
	for i, filter := range read.Filters {
		column, ok := c.column(filter, len(tables))
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if i == 0 {
			sql.WriteString(" WHERE ")
		} else {
			sql.WriteString(" AND ")
		}
		sql.WriteString(column + " = " + c.parameter(i+1))
	}
	for i, order := range read.Order {
		column, ok := c.column(order.Column, len(tables))
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if i == 0 {
			sql.WriteString(" ORDER BY ")
		} else {
			sql.WriteString(", ")
		}
		sql.WriteString(column)
		if order.Desc {
			sql.WriteString(" DESC")
		} else {
			sql.WriteString(" ASC")
		}
	}
	if read.AtMostTwo && c.Provider != "sqlserver" {
		sql.WriteString(" LIMIT 2")
	}
	return sql.String(), nil
}

func (c Compiler) column(column queryable.ColumnRead, total int) (string, bool) {
	if column.Table < 0 || column.Table >= total {
		return "", false
	}
	name, ok := c.quote(column.Name)
	return alias(column.Table) + "." + name, ok
}

func alias(index int) string { return "t" + strconv.Itoa(index) }

func (c Compiler) quote(name string) (string, bool) {
	if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", false
	}
	switch c.Provider {
	case "postgres":
		return quote(name, "\"", "\""), len(name) <= 63
	case "sqlite":
		return quote(name, "\"", "\""), true
	case "mysql":
		return quote(name, "`", "`"), utf8.RuneCountInString(name) <= 64
	case "sqlserver":
		return quote(name, "[", "]"), utf8.RuneCountInString(name) <= 128
	default:
		return "", false
	}
}

func quote(name, open, close string) string {
	return open + strings.ReplaceAll(name, close, close+close) + close
}

func (c Compiler) parameter(position int) string {
	switch c.Provider {
	case "postgres":
		return "$" + strconv.Itoa(position)
	case "sqlserver":
		return "@p" + strconv.Itoa(position)
	default:
		return "?"
	}
}
