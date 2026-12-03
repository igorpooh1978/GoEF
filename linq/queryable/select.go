package queryable

import (
	"reflect"

	"github.com/igorpooh1978/GoEF/goeferr"
	"github.com/igorpooh1978/GoEF/provider"
)

// SelectCompiler translates a validated relational read to the provider's SQL.
// Parameters appear in filter order. AtMostTwo caps the server result for a
// single-result terminal. The compiler never receives argument values.
type SelectCompiler interface {
	Descriptor() provider.Descriptor
	CompileSelect(SelectRead) (string, error)
}

// SelectRead is the provider-neutral relational plan for a detached projection.
type SelectRead struct {
	AtMostTwo  bool
	Tables     []string
	Joins      []JoinRead
	Filters    []ColumnRead
	Order      []OrderRead
	Projection []ColumnRead
}

// ColumnRead is a mapped column positioned within SelectRead.Tables.
type ColumnRead struct {
	Table int
	ReadColumn
}

// JoinRead compares Left and Right for equality. Right introduces the next table.
type JoinRead struct{ Left, Right ColumnRead }

// OrderRead is a resolved column and sort direction.
type OrderRead struct {
	Column ColumnRead
	Desc   bool
}

// Selection is a deferred, reusable detached query and its bound parameters.
// It does not own a connection or a transaction. The zero value is invalid.
type Selection[Result any] struct {
	dialect   provider.Descriptor
	command   provider.Command
	singleSQL string
	args      provider.Bindings
	decode    func([]provider.Value, *Result) bool
}

// Select validates a server-side query and creates its typed result projection.
// Result must be a struct with a direct exported field of the same Go type for
// each projection. Fields not projected retain their zero value.
func Select[Result any](compiler SelectCompiler, q Query, projection ...Projection) (Selection[Result], error) {
	var selection Selection[Result]
	result := reflect.TypeFor[Result]()
	if isNil(compiler) || q.from == nil || q.from.entity.TableName == "" || result.Kind() != reflect.Struct || len(projection) == 0 {
		return selection, goeferr.NewQueryTranslation()
	}
	dialect := compiler.Descriptor()
	if !dialect.Compatible() {
		return selection, goeferr.NewUnsupportedFeature()
	}

	read, sources, ok := resolveJoins(q)
	if !ok {
		return selection, goeferr.NewQueryTranslation()
	}
	var command provider.Command
	args := make(provider.Bindings, 0, len(q.predicates))
	for _, predicate := range q.predicates {
		column, _, ok := resolveColumn(sources, predicate.field)
		if !ok || !predicate.value.IsValid() || !comparableColumn(column) {
			return selection, goeferr.NewQueryTranslation()
		}
		read.Filters = append(read.Filters, column)
		command.Slots = append(command.Slots, provider.Slot{Kind: column.Kind})
		args = append(args, argument(predicate.value, column.Kind))
	}
	for _, order := range q.order {
		column, _, ok := resolveColumn(sources, order.field)
		if !ok || !comparableColumn(column) {
			return selection, goeferr.NewQueryTranslation()
		}
		read.Order = append(read.Order, OrderRead{Column: column, Desc: order.desc})
	}

	fields := make([]mappedField, 0, len(projection))
	seen := make(map[int]bool, len(projection))
	for _, item := range projection {
		column, field, ok := resolveColumn(sources, item.field)
		target, exists := result.FieldByName(item.target)
		if !ok || !exists || !target.IsExported() || target.Anonymous || len(target.Index) != 1 ||
			target.Type != field.typ || seen[target.Index[0]] {
			return selection, goeferr.NewQueryTranslation()
		}
		field.index = target.Index[0]
		seen[field.index] = true
		read.Projection = append(read.Projection, column)
		command.Columns = append(command.Columns, column.Column)
		fields = append(fields, field)
	}

	sql, err := compiler.CompileSelect(read)
	if err != nil || sql == "" {
		return selection, goeferr.NewQueryTranslation()
	}
	command.SQL = sql
	read.AtMostTwo = true
	singleSQL, err := compiler.CompileSelect(read)
	if err != nil || singleSQL == "" {
		return selection, goeferr.NewQueryTranslation()
	}
	return Selection[Result]{dialect, command, singleSQL, args, func(cells []provider.Value, dest *Result) bool {
		target := reflect.ValueOf(dest).Elem()
		for i, field := range fields {
			if !field.store(target.Field(field.index), cells[i]) {
				return false
			}
		}
		return true
	}}, nil
}

func resolveJoins(q Query) (SelectRead, map[*relation]int, bool) {
	read := SelectRead{Tables: []string{q.from.entity.TableName}}
	sources := map[*relation]int{q.from: 0}
	for _, join := range q.joins {
		left, _, ok := resolveColumn(sources, join.left)
		_, exists := sources[join.right.relation]
		if !ok || exists || join.right.relation == nil || join.right.relation.entity.TableName == "" {
			return SelectRead{}, nil, false
		}
		sources[join.right.relation] = len(read.Tables)
		right, _, ok := resolveColumn(sources, join.right)
		if !ok || !comparableColumn(left) || left.Kind != right.Kind {
			return SelectRead{}, nil, false
		}
		read.Tables = append(read.Tables, join.right.relation.entity.TableName)
		read.Joins = append(read.Joins, JoinRead{Left: left, Right: right})
	}
	return read, sources, true
}

func resolveColumn(sources map[*relation]int, ref fieldRef) (ColumnRead, mappedField, bool) {
	index, exists := sources[ref.relation]
	if !exists {
		return ColumnRead{}, mappedField{}, false
	}
	field, ok := ref.resolve()
	return ColumnRead{Table: index, ReadColumn: field.readColumn()}, field, ok
}

func comparableColumn(column ColumnRead) bool { return column.Kind != provider.KindJSON }
