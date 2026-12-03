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

// Features lists the optional query operations shared by the bundled dialects.
const Features = queryable.FeatureLeftJoin | queryable.FeatureCoalesce |
	queryable.FeatureComparison | queryable.FeatureUUIDPagination

// Compiler is embedded in the concrete dialect entry points through delegation.
type Compiler struct {
	Provider string
	Schema   string
}

// Compile renders a parameterized SELECT for one of the bundled dialects.
func (c Compiler) Compile(read queryable.SelectRead) (string, error) {
	if len(read.Tables) == 0 || len(read.Projection) == 0 || len(read.Joins) != len(read.Tables)-1 ||
		(read.Comparisons != nil && len(read.Comparisons) != len(read.Filters)) ||
		(c.Provider == "postgres" && c.Schema == "") {
		return "", goeferr.NewQueryTranslation()
	}
	for index := range read.Fallbacks {
		if index < 0 || index >= len(read.Projection) {
			return "", goeferr.NewQueryTranslation()
		}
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
	limit := limitSQL(c, read)
	if limit != "" && c.Provider == "sqlserver" {
		sql.WriteString("TOP (" + limit + ") ")
	}
	for i, column := range read.Projection {
		if i > 0 {
			sql.WriteString(", ")
		}
		name, ok := c.column(column, len(tables))
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if fallback, present := read.Fallbacks[i]; present {
			other, ok := c.column(fallback, len(tables))
			if !ok || column.Kind != fallback.Kind {
				return "", goeferr.NewQueryTranslation()
			}
			name = "COALESCE(" + name + ", " + other + ")"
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
		if join.Outer {
			sql.WriteString(" LEFT JOIN ")
		} else {
			sql.WriteString(" INNER JOIN ")
		}
		sql.WriteString(tables[rightIndex] + " ON " + left + " = " + right)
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
		op := queryable.CompareEqual
		if read.Comparisons != nil {
			op = read.Comparisons[i]
		}
		operator, ok := comparisonSQL(op)
		if !ok {
			return "", goeferr.NewQueryTranslation()
		}
		if op == queryable.CompareUUIDAfter {
			if filter.Kind != provider.KindUUID {
				return "", goeferr.NewQueryTranslation()
			}
			column = c.uuidOrder(column)
		}
		sql.WriteString(column + operator + c.parameter(i+1))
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
		if order.CanonicalUUID {
			if order.Column.Kind != provider.KindUUID {
				return "", goeferr.NewQueryTranslation()
			}
			column = c.uuidOrder(column)
		}
		sql.WriteString(column)
		if order.Desc {
			sql.WriteString(" DESC")
		} else {
			sql.WriteString(" ASC")
		}
	}
	if limit != "" && c.Provider != "sqlserver" {
		sql.WriteString(" LIMIT " + limit)
	}
	return sql.String(), nil
}

func limitSQL(c Compiler, read queryable.SelectRead) string {
	if read.Limit {
		return c.parameter(len(read.Filters) + 1)
	}
	if read.AtMostTwo {
		return "2"
	}
	return ""
}

func comparisonSQL(operation queryable.Comparison) (string, bool) {
	switch operation {
	case queryable.CompareEqual:
		return " = ", true
	case queryable.CompareNotEqual:
		return " <> ", true
	case queryable.CompareLess:
		return " < ", true
	case queryable.CompareUUIDAfter:
		return " > ", true
	default:
		return "", false
	}
}

// Native PostgreSQL UUID comparison uses byte order. Other dialects use
// fixed-width canonical text and an explicit binary sort, including SQL Server
// whose native uniqueidentifier comparison uses a different byte order.
func (c Compiler) uuidOrder(column string) string {
	switch c.Provider {
	case "sqlserver":
		return "(LOWER(CONVERT(char(36), " + column + ")) COLLATE Latin1_General_100_BIN2)"
	case "mysql":
		return "CAST(LOWER(" + column + ") AS BINARY)"
	case "sqlite":
		return "(LOWER(" + column + ") COLLATE BINARY)"
	default:
		return column
	}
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
